/*
File: call.go
Description: The Call abstraction of one SIP call with Asterisk: answering, rejecting, hanging up,
in-dialog requests and DTMF sending.
Authors: liraRaphael and Claude (AI)
*/

package sip

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/emiago/sipgo"
	sipmsg "github.com/emiago/sipgo/sip"
	"go.uber.org/zap"

	"github.com/liraRaphael/modem2sip-client/observability"
)

// Direction tells who started the call.
type Direction int

const (
	Inbound  Direction = iota // Asterisk called us: dial on the phone line
	Outbound                  // we called Asterisk
)

// Call is one call with Asterisk. Reading gives the audio that Asterisk sends
// and writing sends audio to it, both as PCM16 at 8 kHz. Start using the audio
// once the call is answered.
type Call interface {
	io.ReadWriter

	// Direction tells who started the call.
	Direction() Direction
	// Number is the extension Asterisk asked for (inbound), or the one that
	// was dialed (outbound).
	Number() string
	// CallerID is the number of the caller, when known.
	CallerID() string

	// Ringing, Answer and Reject are only for inbound calls.
	Ringing() error
	Answer() error
	Reject(status int) error
	// Hangup ends the call in any state.
	Hangup(ctx context.Context) error
	// Done is closed when the call ends, from either side.
	Done() <-chan struct{}

	// DTMF is never closed: select on Done as well.
	DTMF() <-chan byte
	// SendDTMF sends one key press to the other side.
	SendDTMF(digit byte) error
	// Transfers delivers the number of a REFER. Never closed.
	Transfers() <-chan string
}

// dialog is what sipgo's client and server dialogs have in common.
type dialog interface {
	Context() context.Context
	Bye(ctx context.Context) error
	ReadBye(req *sipmsg.Request, tx sipmsg.ServerTransaction) error
	Do(ctx context.Context, req *sipmsg.Request) (*sipmsg.Response, error)
	Close() error
}

// inviteServer is the part of an inbound dialog used before it is answered.
type inviteServer interface {
	Respond(status int, reason string, body []byte, headers ...sipmsg.Header) error
	RespondSDP(sdp []byte) error
}

// call is the Call implementation, for both directions.
type call struct {
	*media
	direction Direction
	number    string
	callerID  string
	localIP   string
	callID    string

	dialog dialog
	invite inviteServer       // nil on outbound calls
	cancel context.CancelFunc // gives up dialing, outbound only

	mu       sync.Mutex // guards answered and rejected
	answered bool
	rejected bool

	decided chan struct{} // closed once answered, rejected or ended
	decide  sync.Once
	done    chan struct{}
	finish  sync.Once
	onEnd   func()

	transfers chan string
	timeout   time.Duration // of requests inside the dialog
}

// newCall creates a call that has no dialog yet.
func newCall(direction Direction, m *media, localIP, number, callerID string) *call {
	return &call{
		media:     m,
		direction: direction,
		number:    number,
		callerID:  callerID,
		localIP:   localIP,
		decided:   make(chan struct{}),
		done:      make(chan struct{}),
		transfers: make(chan string, 1),
		timeout:   10 * time.Second,
	}
}

// Direction returns who started the call.
func (c *call) Direction() Direction { return c.direction }

// Number returns the extension requested or dialed.
func (c *call) Number() string { return c.number }

// CallerID returns the number of the caller, or empty when unknown.
func (c *call) CallerID() string { return c.callerID }

// setCallID associates the SIP dialog ID with the call for log correlation.
func (c *call) setCallID(callID string) {
	c.callID = callID
}

// Done returns a channel closed when the call ends.
func (c *call) Done() <-chan struct{} { return c.done }

// Transfers returns the channel of numbers received by REFER.
func (c *call) Transfers() <-chan string { return c.transfers }

func (c *call) logFields(extra ...zap.Field) []zap.Field {
	direction := "unknown"
	if c.direction == Inbound {
		direction = "inbound"
	} else if c.direction == Outbound {
		direction = "outbound"
	}
	fields := []zap.Field{
		zap.String("entity", "sip_call"),
		zap.String("call_direction", direction),
		zap.String("number", c.number),
		zap.String("caller_id", c.callerID),
	}
	fields = append(fields, observability.Call(c.callID, c.media.port())...)
	fields = append(fields, extra...)
	return fields
}

// inDialog sends a request inside the established dialog.
func (c *call) inDialog(ctx context.Context, method sipmsg.RequestMethod, headers []sipmsg.Header, body []byte) error {
	var contact *sipmsg.ContactHeader
	switch d := c.dialog.(type) {
	case *sipgo.DialogClientSession:
		if d.InviteResponse != nil {
			contact = d.InviteResponse.Contact()
		} else {
			c.media.log.Warn("SIP dialog has no INVITE response",
				c.logFields(zap.String("method", method.String()))...)
		}
	case *sipgo.DialogServerSession:
		if d.InviteRequest != nil {
			contact = d.InviteRequest.Contact()
		} else {
			c.media.log.Warn("SIP server dialog has no INVITE request",
				c.logFields(zap.String("method", method.String()))...)
		}
	default:
		c.media.log.Debug("SIP dialog type is unsupported",
			c.logFields(zap.String("method", method.String()),
				zap.String("raw_dialog_type", fmt.Sprintf("%T", d)))...)
	}
	if contact == nil {
		err := errors.New("sip: the call has no dialog yet")
		c.media.log.Error("failed to build in-dialog SIP request",
			c.logFields(zap.String("method", method.String()), zap.Error(err))...)
		return err
	}
	req := sipmsg.NewRequest(method, contact.Address)
	for _, h := range headers {
		req.AppendHeader(h)
	}
	req.SetBody(body)
	res, err := c.dialog.Do(ctx, req)
	if err != nil {
		wrapped := fmt.Errorf("sip: %s: %w", method, err)
		c.media.log.Error("in-dialog SIP request failed",
			c.logFields(zap.String("method", method.String()), zap.Error(err))...)
		return wrapped
	}
	if !res.IsSuccess() {
		err := fmt.Errorf("sip: %s: answered %d %s", method, res.StatusCode, res.Reason)
		c.media.log.Warn("in-dialog SIP request rejected",
			c.logFields(zap.String("method", method.String()),
				zap.Int("sip_status", res.StatusCode),
				zap.String("sip_reason", res.Reason))...)
		return err
	}
	c.media.log.Debug("in-dialog SIP request completed",
		c.logFields(zap.String("method", method.String()),
			zap.String("raw_request", req.String()),
			zap.String("raw_response", res.String()))...)
	return nil
}

// SendDTMF uses RTP events, or SIP INFO when the other side has none.
func (c *call) SendDTMF(digit byte) error {
	err := c.media.SendDTMF(digit)
	if !errors.Is(err, errNoDTMFEvents) {
		if err != nil {
			c.media.log.Warn("failed to send DTMF over RTP",
				c.logFields(zap.Error(err))...)
		} else {
			c.media.log.Debug("DTMF sent over RTP",
				c.logFields(zap.Bool("digit_present", digit != 0),
					zap.Uint8("raw_dtmf", digit))...)
		}
		return err
	}
	c.media.log.Debug("sending DTMF over SIP INFO",
		zap.String("digit", string(digit)),
		zap.String("entity", "sip_call"),
		zap.String("number", c.number),
		zap.String("caller_id", c.callerID),
		zap.String("raw_dtmf", fmt.Sprintf("Signal=%c\r\nDuration=%d", digit, c.media.dtmfPackets*20)))
	ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
	defer cancel()
	err = c.inDialog(ctx, sipmsg.INFO,
		[]sipmsg.Header{sipmsg.NewHeader("Content-Type", "application/dtmf-relay")},
		fmt.Appendf(nil, "Signal=%c\r\nDuration=%d\r\n", digit, c.media.dtmfPackets*20))
	if err != nil {
		c.media.log.Error("failed to send DTMF over SIP INFO",
			c.logFields(zap.Error(err))...)
	}
	return err
}

// end releases the call. It is safe to call more than once.
func (c *call) end() {
	c.endWithReason("unspecified")
}

// endWithReason releases the call and records why it ended.
func (c *call) endWithReason(reason string) {
	c.finish.Do(func() {
		c.decide.Do(func() { close(c.decided) })
		c.media.close()
		if c.dialog != nil {
			if err := c.dialog.Close(); err != nil {
				c.media.log.Warn("failed to close SIP dialog",
					c.logFields(zap.String("reason", reason), zap.Error(err))...)
			} else {
				c.media.log.Debug("SIP dialog closed",
					c.logFields(zap.String("reason", reason),
						zap.String("raw_state", fmt.Sprintf("dialog=%T", c.dialog)))...)
			}
		} else {
			c.media.log.Debug("SIP call ended without a dialog",
				c.logFields(zap.String("reason", reason),
					zap.String("raw_state", "dialog=nil"))...)
		}
		c.media.log.Info("call ended",
			c.logFields(zap.String("reason", reason))...)
		if c.onEnd != nil {
			c.onEnd()
		} else {
			c.media.log.Debug("SIP call has no end callback",
				c.logFields(zap.String("reason", reason),
					zap.String("raw_state", "onEnd=nil"))...)
		}
		close(c.done)
	})
}

// pendingInvite returns the invite of a call that is still ringing. It must be
// called with mu held.
func (c *call) pendingInvite() (inviteServer, error) {
	switch {
	case c.invite == nil:
		err := errors.New("sip: only inbound calls can be answered or rejected")
		c.media.log.Warn("pending SIP invite is unavailable",
			c.logFields(zap.Error(err))...)
		return nil, err
	case c.dialog == nil:
		err := ErrCallEnded
		c.media.log.Warn("pending SIP invite has no dialog",
			c.logFields(zap.Error(err))...)
		return nil, err
	case c.rejected || c.dialog.Context().Err() != nil:
		c.media.log.Debug("pending SIP invite has already ended",
			c.logFields(zap.Bool("rejected", c.rejected),
				zap.String("raw_state", fmt.Sprintf("rejected=%t dialog_error=%v", c.rejected, c.dialog.Context().Err())))...)
		return nil, ErrCallEnded
	case c.answered:
		err := errors.New("sip: call already answered")
		c.media.log.Warn("pending SIP invite was answered twice",
			c.logFields(zap.Error(err))...)
		return nil, err
	}
	return c.invite, nil
}

// Ringing sends 180 Ringing on an inbound call not yet answered.
func (c *call) Ringing() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	invite, err := c.pendingInvite()
	if err != nil {
		c.media.log.Warn("failed to validate call for ringing",
			c.logFields(zap.Error(err))...)
		return err
	}
	if err := invite.Respond(sipmsg.StatusRinging, "Ringing", nil); err != nil {
		c.media.log.Warn("failed to send SIP ringing response",
			c.logFields(zap.Int("sip_status", sipmsg.StatusRinging), zap.Error(err))...)
		return err
	}
	c.media.log.Debug("SIP ringing response sent",
		c.logFields(zap.Int("sip_status", sipmsg.StatusRinging),
			zap.String("raw_response", "SIP/2.0 180 Ringing"))...)
	return nil
}

// answerSDP describes our audio with only the codec chosen from the offer.
func (c *call) answerSDP() []byte {
	remote, _ := c.media.session()
	return buildSDP(c.localIP, c.media.port(), c.media.sdpID, []uint8{remote.codec}, remote.dtmf, c.media.crypto(remote.tag)...)
}

// Answer picks up the call and waits for Asterisk to confirm it.
func (c *call) Answer() error {
	c.mu.Lock()
	invite, err := c.pendingInvite()
	if err != nil {
		c.mu.Unlock()
		c.media.log.Warn("failed to validate call for answer",
			c.logFields(zap.Error(err))...)
		return err
	}
	c.answered = true
	c.mu.Unlock()

	defer c.decide.Do(func() { close(c.decided) })
	c.media.log.Info("answering call",
		c.logFields()...)
	sdp := c.answerSDP()
	if err := invite.RespondSDP(sdp); err != nil {
		c.media.log.Error("failed to answer SIP call",
			c.logFields(zap.Error(err))...)
		c.end()
		wrapped := fmt.Errorf("sip: answer: %w", err)
		return wrapped
	}
	c.media.log.Debug("SIP answer sent",
		c.logFields(zap.ByteString("raw_sdp", sdp))...)
	return nil
}

// Reject refuses a ringing call with a SIP status, such as 486 (busy).
func (c *call) Reject(status int) error {
	if status < 300 || status > 699 {
		err := fmt.Errorf("sip: invalid reject status %d", status)
		c.media.log.Warn("invalid SIP reject status",
			c.logFields(zap.Int("sip_status", status), zap.Error(err))...)
		return err
	}

	c.mu.Lock()
	invite, err := c.pendingInvite()
	if err != nil {
		c.mu.Unlock()
		c.media.log.Warn("failed to validate call for reject",
			c.logFields(zap.Int("sip_status", status), zap.Error(err))...)
		return err
	}
	c.rejected = true
	c.mu.Unlock()

	defer c.endWithReason("local SIP hangup")
	if err := invite.Respond(status, reasonPhrase(status), nil); err != nil {
		c.media.log.Error("failed to send SIP rejection",
			c.logFields(zap.Int("sip_status", status), zap.Error(err))...)
		return fmt.Errorf("sip: reject: %w", err)
	}
	c.media.log.Info("call rejected",
		c.logFields(zap.Int("sip_status", status))...)
	return nil
}

// Hangup ends the call: it rejects a ringing inbound call, cancels one still being dialed
// and sends BYE otherwise.
func (c *call) Hangup(ctx context.Context) error {
	select {
	case <-c.done:
		c.media.log.Debug("call is already ended",
			c.logFields(zap.String("operation", "hangup"),
				zap.String("raw_state", "done=closed"))...)
		return nil
	default:
		c.media.log.Debug("local hangup requested",
			c.logFields(zap.String("operation", "hangup"),
				zap.String("raw_state", "done=open"))...)
	}

	c.mu.Lock()
	ringing := c.invite != nil && !c.answered
	c.mu.Unlock()
	if ringing {
		c.media.log.Info("rejecting ringing call during local hangup",
			c.logFields(zap.Int("sip_status", sipmsg.StatusGlobalDecline))...)
		return c.Reject(sipmsg.StatusGlobalDecline)
	}

	defer c.endWithReason("local SIP hangup")
	if c.dialog == nil { // still being dialed
		if c.cancel != nil {
			c.cancel()
			c.media.log.Debug("dial canceled during local hangup",
				c.logFields(zap.String("operation", "hangup"),
					zap.String("raw_state", "cancel=invoked"))...)
		} else {
			c.media.log.Debug("dial ended without a cancel callback",
				c.logFields(zap.String("operation", "hangup"),
					zap.String("raw_state", "cancel=nil"))...)
		}
		return nil
	}
	if err := c.dialog.Bye(ctx); err != nil {
		c.media.log.Error("failed to send SIP BYE",
			c.logFields(zap.Error(err))...)
		return fmt.Errorf("sip: hang up: %w", err)
	}
	c.media.log.Debug("SIP BYE sent",
		c.logFields(zap.String("operation", "hangup"),
			zap.String("raw_request", "BYE SIP/2.0"))...)
	return nil
}

// reasonPhrase returns the reason text for a reject status, or "Rejected" for others.
func reasonPhrase(status int) string {
	switch status {
	case sipmsg.StatusBusyHere:
		return "Busy Here"
	case sipmsg.StatusTemporarilyUnavailable:
		return "Temporarily Unavailable"
	case sipmsg.StatusNotFound:
		return "Not Found"
	case sipmsg.StatusServiceUnavailable:
		return "Service Unavailable"
	case sipmsg.StatusGlobalDecline:
		return "Decline"
	default:
		return "Rejected"
	}
}
