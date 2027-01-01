/*
File: sip_astirsk_client.go
Description: SIP client that registers on Asterisk, places and receives calls and handles in-dialog requests
(INVITE, ACK, BYE, OPTIONS, INFO, UPDATE and REFER).
Authors: liraRaphael and Claude (AI)
*/

// Package sip connects to an Asterisk server as a SIP endpoint: it registers,
// places and receives calls and carries their G.711 audio over RTP.
package sip

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo"
	sipmsg "github.com/emiago/sipgo/sip"
	"go.uber.org/zap"
	"go.uber.org/zap/exp/zapslog"

	"github.com/liraRaphael/modem2sip-client/observability"
)

// Client is the connection with Asterisk.
type Client interface {
	// Start listens for SIP and registers the account. ctx limits the start.
	Start(ctx context.Context) error
	// Dial calls an extension and returns when it answers. Canceling ctx
	// gives up the call.
	Dial(ctx context.Context, number string, options DialOptions) (Call, error)
	// Incoming delivers the calls from Asterisk, still ringing. Each one must
	// be answered or rejected.
	Incoming() <-chan Call
	// Close hangs up the calls and unregisters.
	Close() error
}

// DialOptions identifies who is calling, taken from the phone line.
type DialOptions struct {
	// CallerID is the caller number. Asterisk only uses it when the endpoint
	// has trust_id_inbound=yes.
	CallerID   string
	CallerName string
	// OnEarlyMedia is called once when Asterisk sends audio before answering
	// (183). The audio of the call can be used from then on. It must not block.
	OnEarlyMedia func(Call)
}

var errNotRunning = errors.New("sip: client is not running")

// asteriskClient is the Client implementation built on sipgo.
type asteriskClient struct {
	config   Config
	log      *zap.Logger
	incoming chan Call
	trusted  []net.IP // addresses of the Asterisk server

	ua           *sipgo.UserAgent
	client       *sipgo.Client
	server       *sipgo.Server
	dialogs      sipgo.DialogUA
	tls          *tls.Config
	registration *registration
	stop         context.CancelFunc
	background   sync.WaitGroup

	mu      sync.Mutex // guards the fields below
	running bool
	started bool
	calls   map[string]*call // by dialog ID
	active  map[*call]struct{}
}

// NewClient validates the configuration. A nil logger uses the default one.
func NewClient(config Config, log *zap.Logger) (Client, error) {
	config, err := config.normalize()
	if err != nil {
		return nil, err
	}
	if log == nil {
		log = zap.NewNop()
	}
	return &asteriskClient{
		config:   config,
		log:      log,
		incoming: make(chan Call, config.IncomingBuffer),
		calls:    make(map[string]*call),
		active:   make(map[*call]struct{}),
	}, nil
}

// Incoming returns the channel of ringing calls from Asterisk.
func (a *asteriskClient) Incoming() <-chan Call { return a.incoming }

// Start starts the client and releases its resources on failure.
// It can only be called once.
func (a *asteriskClient) Start(ctx context.Context) error {
	a.mu.Lock()
	if a.started {
		a.mu.Unlock()
		return errors.New("sip: client already started")
	}
	a.started = true
	a.mu.Unlock()

	if err := a.start(ctx); err != nil {
		a.shutdown()
		return err
	}
	return nil
}

// start resolves the server, opens the SIP listener and registers the account,
// unless registration is disabled.
func (a *asteriskClient) start(ctx context.Context) error {
	host, port, err := a.config.serverHostPort()
	if err != nil {
		return err
	}
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return fmt.Errorf("sip: resolve %s: %w", host, err)
	}
	for _, address := range addresses {
		a.trusted = append(a.trusted, address.IP)
	}

	if a.config.LocalIP == "" {
		if a.config.LocalIP, err = localIPFor(a.config.Server); err != nil {
			return err
		}
	}

	a.log.Debug("starting SIP client", zap.String("server", a.config.Server), zap.String("transport", a.config.Transport),
		zap.String("local_ip", a.config.LocalIP), zap.Any("server_addresses", addresses), zap.Bool("srtp", a.config.SRTP))
	uaOptions := []sipgo.UserAgentOption{sipgo.WithUserAgent(a.config.UserAgent)}
	if a.config.Transport == TransportTLS {
		if a.tls, err = a.config.tlsConfig(); err != nil {
			return fmt.Errorf("sip: TLS: %w", err)
		}
		uaOptions = append(uaOptions, sipgo.WithUserAgenTLSConfig(a.tls))
	} else if a.config.SRTP {
		a.log.Warn("SRTP without TLS: the audio keys travel in clear text")
	}
	if a.ua, err = sipgo.NewUA(uaOptions...); err != nil {
		return fmt.Errorf("sip: create user agent: %w", err)
	}
	if a.server, err = sipgo.NewServer(a.ua, sipgo.WithServerLogger(a.libraryLog())); err != nil {
		return fmt.Errorf("sip: create server: %w", err)
	}
	a.server.OnInvite(a.onInvite)
	a.server.OnAck(a.onAck)
	a.server.OnBye(a.onBye)
	a.server.OnOptions(a.onOptions) // Asterisk uses it to check we are alive
	a.server.OnInfo(a.onInfo)
	a.server.OnUpdate(a.onUpdate)
	a.server.OnRefer(a.onRefer)

	listenCtx, stop := context.WithCancel(context.Background())
	a.stop = stop
	localPort, err := a.listen(listenCtx)
	if err != nil {
		return err
	}

	options := []sipgo.ClientOption{
		sipgo.WithClientHostname(a.config.LocalIP),
		sipgo.WithClientLogger(a.libraryLog()),
		sipgo.WithClientNAT(),
	}
	if a.config.Transport == TransportUDP {
		// Send from the listening socket, so replies and calls share it.
		options = append(options,
			sipgo.WithClientPort(localPort),
			sipgo.WithClientConnectionAddr(net.JoinHostPort(a.config.LocalIP, strconv.Itoa(localPort))))
	}
	if a.client, err = sipgo.NewClient(a.ua, options...); err != nil {
		return fmt.Errorf("sip: create client: %w", err)
	}

	contact := sipmsg.ContactHeader{Address: sipmsg.Uri{
		Scheme: "sip", User: a.config.Username, Host: a.config.LocalIP, Port: localPort,
	}}
	if a.config.Transport != TransportUDP {
		contact.Address.UriParams = sipmsg.NewParams()
		contact.Address.UriParams.Add("transport", a.config.Transport)
	}
	a.dialogs = sipgo.DialogUA{Client: a.client, ContactHDR: contact}

	a.mu.Lock()
	a.running = true
	a.mu.Unlock()

	if a.config.DisableRegistration {
		return nil
	}
	reg := &registration{
		client:  a.client,
		auth:    sipgo.DigestAuth{Username: a.config.Username, Password: a.config.Password},
		server:  a.uri("", host, port),
		account: a.uri(a.config.Username, host, 0),
		contact: contact,
		callID:  sipmsg.CallIDHeader(sipmsg.GenerateTagN(32)),
		timeout: a.config.RequestTimeout,
		retry:   a.config.RegisterRetry,
	}
	granted, err := reg.register(ctx, a.config.RegisterExpiry)
	if err != nil {
		return err
	}
	a.registration = reg
	a.log.Info("SIP registration completed",
		zap.String("entity", "sip_registration"),
		zap.String("username", a.config.Username),
		zap.Duration("granted", granted))
	a.background.Go(func() {
		reg.keep(listenCtx, a.config.RegisterExpiry, granted, a.log)
	})
	return nil
}

// listen serves SIP until ctx ends and returns the port in use.
func (a *asteriskClient) listen(ctx context.Context) (int, error) {
	ready := make(chan string, 1)
	failed := make(chan error, 1)
	listenCtx := context.WithValue(ctx, sipgo.ListenReadyCtxKey,
		sipgo.ListenReadyFuncCtxValue(func(_, address string) { ready <- address }))
	address := net.JoinHostPort(a.config.LocalIP, strconv.Itoa(a.config.LocalPort))

	a.background.Go(func() {
		var err error
		if a.tls != nil {
			err = a.server.ListenAndServeTLS(listenCtx, a.config.Transport, address, a.tls)
		} else {
			err = a.server.ListenAndServe(listenCtx, a.config.Transport, address)
		}
		if ctx.Err() == nil {
			a.log.Error("SIP listener stopped", zap.Error(err))
		}
		failed <- err
	})

	select {
	case err := <-failed:
		return 0, fmt.Errorf("sip: listen on %s: %w", address, err)
	case listening := <-ready:
		// The socket is registered just after ready fires, and requests must
		// not be sent before that.
		for range 100 {
			if conn, err := a.server.TransportLayer().GetConnection(a.config.Transport, listening); a.config.Transport != TransportUDP || err == nil && conn != nil {
				if conn != nil {
					conn.TryClose() // releases the reference taken by GetConnection
				}
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		_, port, err := net.SplitHostPort(listening)
		if err != nil {
			return 0, fmt.Errorf("sip: listen on %s: %w", address, err)
		}
		return strconv.Atoi(port)
	}
}

// uri builds an address on the server, with the transport in use.
func (a *asteriskClient) uri(user, host string, port int) sipmsg.Uri {
	uri := sipmsg.Uri{Scheme: "sip", User: user, Host: host, Port: port}
	if a.config.Transport != TransportUDP {
		uri.UriParams = sipmsg.NewParams()
		uri.UriParams.Add("transport", a.config.Transport)
	}
	return uri
}

// libraryLog hands the logs of the SIP library to zap.
func (a *asteriskClient) libraryLog() *slog.Logger {
	return slog.New(zapslog.NewHandler(a.log.Core(), zapslog.WithName("sipgo")))
}

// newMedia opens the RTP session of a new call, trusting the server addresses.
func (a *asteriskClient) newMedia() (*media, error) {
	m, err := newMedia(a.config, a.trusted)
	if err != nil {
		return nil, err
	}
	m.log = a.log.With(zap.Int("rtp_port", m.port()))
	return m, nil
}

// track makes a call known, so that Close hangs it up.
func (a *asteriskClient) track(c *call) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.running {
		return errNotRunning
	}
	a.active[c] = struct{}{}
	c.onEnd = func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.active, c)
		for id, other := range a.calls {
			if other == c {
				delete(a.calls, id)
			}
		}
	}
	return nil
}

// setDialogID indexes a tracked call by its dialog ID. Calls already ended are ignored.
func (a *asteriskClient) setDialogID(id string, c *call) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.active[c]; ok {
		a.calls[id] = c
	}
}

// findCall matches a request from Asterisk to its call, in either direction.
func (a *asteriskClient) findCall(req *sipmsg.Request) *call {
	a.mu.Lock()
	defer a.mu.Unlock()
	if id, err := sipmsg.DialogIDFromRequestUAS(req); err == nil {
		if c := a.calls[id]; c != nil && c.direction == Inbound {
			return c
		}
	}
	if id, err := sipmsg.DialogIDFromRequestUAC(req); err == nil {
		if c := a.calls[id]; c != nil && c.direction == Outbound {
			return c
		}
	}
	return nil
}

// Dial implements Client.Dial. It returns a RejectedError when Asterisk refuses the call.
func (a *asteriskClient) Dial(ctx context.Context, number string, options DialOptions) (Call, error) {
	if !isDialable(number) {
		return nil, fmt.Errorf("sip: invalid number %q", number)
	}
	if options.CallerID != "" && !isDialable(options.CallerID) {
		options.CallerID = "" // the line gave nothing usable
	}

	a.mu.Lock()
	running := a.running
	a.mu.Unlock()
	if !running {
		return nil, errNotRunning
	}

	m, err := a.newMedia()
	if err != nil {
		return nil, err
	}
	c := newCall(Outbound, m, a.config.LocalIP, number, options.CallerID)
	c.timeout = a.config.RequestTimeout
	a.log.Info("call dialing",
		zap.String("entity", "sip_call"),
		zap.String("destination", number),
		zap.String("caller_id", options.CallerID),
		zap.String("caller_name", options.CallerName),
		zap.Any("raw_dial_options", options))
	// Close cancels the context to give up a call still being dialed. It must be
	// set before the call is tracked.
	ctx, c.cancel = context.WithCancel(ctx)
	defer c.cancel()
	if err := a.track(c); err != nil {
		c.end()
		return nil, err
	}
	if err := a.invite(ctx, c, options); err != nil {
		c.end()
		return nil, fmt.Errorf("sip: call %s: %w", number, err)
	}
	return c, nil
}

// invite sends the INVITE of an outbound call and waits for the answer.
func (a *asteriskClient) invite(ctx context.Context, c *call, options DialOptions) error {
	host, port, err := a.config.serverHostPort()
	if err != nil {
		return err
	}

	// The From user stays the account, which is how Asterisk finds our
	// endpoint. The caller goes in the display name and identity header.
	from := &sipmsg.FromHeader{
		DisplayName: sanitizeName(options.CallerName),
		Address:     a.uri(a.config.Username, host, 0),
		Params:      sipmsg.NewParams(),
	}
	from.Params.Add("tag", sipmsg.GenerateTagN(16))
	headers := []sipmsg.Header{from, sipmsg.NewHeader("Content-Type", "application/sdp")}
	if options.CallerID != "" {
		identity := "<sip:" + options.CallerID + "@" + host + ">"
		if from.DisplayName != "" {
			identity = `"` + from.DisplayName + `" ` + identity
		}
		headers = append(headers, sipmsg.NewHeader("P-Asserted-Identity", identity))
	}

	offer := buildSDP(a.config.LocalIP, c.media.port(), c.media.sdpID, c.media.codecs, uint8(a.config.DTMFPayload), c.media.crypto("")...)
	dialog, err := a.dialogs.Invite(ctx, a.uri(c.number, host, port), offer, headers...)
	if err != nil {
		return err
	}

	early := false
	err = dialog.WaitAnswer(ctx, sipgo.AnswerOptions{Username: a.config.Username, Password: a.config.Password,
		OnResponse: func(res *sipmsg.Response) error {
			a.log.Info("call progress received",
				zap.String("entity", "sip_call"),
				zap.String("number", c.number),
				zap.Int("sip_status", res.StatusCode),
				zap.String("reason", res.Reason),
				zap.String("raw_response", res.String()))
			if early || options.OnEarlyMedia == nil || !res.IsProvisional() || len(res.Body()) == 0 {
				return nil
			}
			remote, err := parseSDP(res.Body(), c.media.codecs...)
			if err != nil || !c.media.accepts(remote) {
				a.log.Warn("unusable early media ignored", zap.Error(err))
				return nil
			}
			early = true
			c.media.setRemote(remote)
			options.OnEarlyMedia(c)
			return nil
		}})
	if err != nil {
		if response, ok := errors.AsType[*sipgo.ErrDialogResponse](err); ok {
			return &RejectedError{Status: response.Res.StatusCode, Reason: response.Res.Reason}
		}
		return err
	}

	c.dialog = dialog
	c.setCallID(dialog.ID)
	a.setDialogID(dialog.ID, c)
	if err := dialog.Ack(ctx); err != nil {
		return err
	}

	remote, err := parseSDP(dialog.InviteResponse.Body(), c.media.codecs...)
	if err == nil && !c.media.accepts(remote) {
		err = errors.New("sip: the answer does not match our SRTP setting")
	}
	if err != nil {
		byeCtx, cancel := context.WithTimeout(context.Background(), a.config.RequestTimeout)
		defer cancel()
		_ = dialog.Bye(byeCtx)
		return err
	}
	c.media.setRemote(remote)
	return nil
}

// RejectedError is returned by Dial when Asterisk refuses the call.
type RejectedError struct {
	Status int
	Reason string
}

// Error returns the SIP status and reason of the refusal.
func (e *RejectedError) Error() string {
	return fmt.Sprintf("rejected: %d %s", e.Status, e.Reason)
}

// fromServer reports whether a request comes from Asterisk. Anything else is
// refused, or anyone reaching the port could make the modem dial.
func (a *asteriskClient) fromServer(req *sipmsg.Request) bool {
	host, _, err := net.SplitHostPort(req.Source())
	return err == nil && containsIP(a.trusted, net.ParseIP(host))
}

// respond answers a request without a body, logging failures.
func (a *asteriskClient) respond(req *sipmsg.Request, tx sipmsg.ServerTransaction, status int, reason string) {
	if err := tx.Respond(sipmsg.NewResponseFromRequest(req, status, reason, nil)); err != nil {
		a.log.Warn("SIP response failed", zap.Stringer("method", req.Method), zap.Error(err))
	}
}

// onInvite must not return while the call rings, as that ends the transaction.
func (a *asteriskClient) onInvite(req *sipmsg.Request, tx sipmsg.ServerTransaction) {
	if !a.fromServer(req) {
		a.log.Warn("SIP call refused from unknown address", zap.String("source", req.Source()))
		a.respond(req, tx, sipmsg.StatusForbidden, "Forbidden")
		return
	}
	if to := req.To(); to != nil && to.Params.Has("tag") {
		a.onReinvite(req, tx)
		return
	}

	codecs, _ := a.config.payloads() // validated by normalize
	remote, err := parseSDP(req.Body(), codecs...)
	if err != nil || (remote.key != nil) != a.config.SRTP {
		a.log.Warn("SIP call refused: unusable SDP", zap.Error(err), zap.Bool("srtp_offered", remote.key != nil))
		a.respond(req, tx, sipmsg.StatusNotAcceptableHere, "Not Acceptable Here")
		return
	}
	m, err := a.newMedia()
	if err != nil {
		a.log.Warn("SIP call refused", zap.Error(err))
		a.respond(req, tx, sipmsg.StatusInternalServerError, "Server Internal Error")
		return
	}
	m.setRemote(remote)

	var callerID string
	if from := req.From(); from != nil {
		callerID = from.Address.User
	}
	c := newCall(Inbound, m, a.config.LocalIP, req.Recipient.User, callerID)
	c.timeout = a.config.RequestTimeout
	callID := ""
	if dialogCallID := req.CallID(); dialogCallID != nil {
		callID = dialogCallID.String()
	}
	c.setCallID(callID)
	a.log.Info("call received",
		zap.String("entity", "sip_call"),
		zap.String("call_id", callID),
		zap.String("destination", req.Recipient.User),
		zap.String("caller_id", callerID),
		zap.String("source", req.Source()),
		zap.String("raw_request", req.String()))

	dialog, err := a.dialogs.ReadInvite(req, tx)
	if err != nil {
		c.end()
		a.respond(req, tx, sipmsg.StatusBadRequest, "Bad Request")
		return
	}
	c.dialog, c.invite = dialog, dialog
	c.setCallID(dialog.ID)
	if err := a.track(c); err != nil {
		_ = c.Reject(sipmsg.StatusServiceUnavailable)
		return
	}
	a.setDialogID(dialog.ID, c)
	// Covers both CANCEL while ringing and the end of an answered call.
	context.AfterFunc(dialog.Context(), c.end)

	if err := c.Ringing(); err != nil {
		c.end()
		return
	}
	select {
	case a.incoming <- c:
	default:
		_ = c.Reject(sipmsg.StatusBusyHere)
		return
	}

	select {
	case <-c.decided:
	case <-time.After(a.config.RingTimeout):
		if c.Reject(sipmsg.StatusTemporarilyUnavailable) != nil {
			<-c.decided // being answered right now
		}
	}
}

// onReinvite accepts changes to a running call, such as Asterisk moving the
// audio elsewhere or putting it on hold.
func (a *asteriskClient) onReinvite(req *sipmsg.Request, tx sipmsg.ServerTransaction) {
	c := a.findCall(req)
	if c == nil {
		a.respond(req, tx, sipmsg.StatusCallTransactionDoesNotExists, "Call Does Not Exist")
		return
	}
	if len(req.Body()) > 0 {
		remote, err := parseSDP(req.Body(), c.media.codecs...)
		if err != nil || !c.media.accepts(remote) {
			a.respond(req, tx, sipmsg.StatusNotAcceptableHere, "Not Acceptable Here")
			return
		}
		c.media.setRemote(remote)
	}

	a.log.Info("call re-INVITE received",
		zap.String("entity", "sip_call"),
		zap.String("number", c.number),
		zap.String("call_id", c.callID))
	a.log.Debug("SIP re-INVITE raw",
		zap.String("entity", "sip_call"),
		zap.String("raw_request", req.String()))
	res := sipmsg.NewSDPResponseFromRequest(req, c.answerSDP())
	res.AppendHeader(sipmsg.HeaderClone(&a.dialogs.ContactHDR))
	if err := tx.Respond(res); err != nil {
		a.log.Warn("SIP re-INVITE failed", zap.Error(err))
		return
	}
	select {
	case <-tx.Acks():
	case <-tx.Done():
	case <-time.After(a.config.RequestTimeout):
	}
}

// onAck confirms the dialog of an answered inbound call.
func (a *asteriskClient) onAck(req *sipmsg.Request, tx sipmsg.ServerTransaction) {
	c := a.findCall(req)
	if c == nil || !a.fromServer(req) {
		return
	}
	if dialog, ok := c.dialog.(*sipgo.DialogServerSession); ok {
		// The ACK of a re-INVITE has another CSeq and needs nothing.
		if err := dialog.ReadAck(req, tx); err != nil && !errors.Is(err, sipgo.ErrDialogInvalidCseq) {
			a.log.Warn("SIP ACK failed", zap.Error(err))
		}
	}
}

// onBye ends the call that Asterisk hung up.
func (a *asteriskClient) onBye(req *sipmsg.Request, tx sipmsg.ServerTransaction) {
	c := a.findCall(req)
	if c == nil || !a.fromServer(req) {
		a.respond(req, tx, sipmsg.StatusCallTransactionDoesNotExists, "Call Does Not Exist")
		return
	}
	if err := c.dialog.ReadBye(req, tx); err != nil {
		a.log.Warn("SIP BYE failed", zap.Error(err))
	}
	reason := "remote SIP BYE"
	if header := req.GetHeader("Reason"); header != nil {
		reason = "remote SIP BYE: " + header.Value()
	}
	fields := []zap.Field{
		zap.String("event", "sip_bye_received"),
		zap.String("entity", "sip_call"),
		zap.String("number", c.number),
		zap.String("reason", reason),
		zap.String("raw_request", req.String()),
	}
	fields = append(fields, observability.Call(c.callID, c.media.port())...)
	a.log.Info("remote call hangup received", fields...)
	c.endWithReason(reason)
}

// onOptions answers keep-alive probes with 200 OK.
func (a *asteriskClient) onOptions(req *sipmsg.Request, tx sipmsg.ServerTransaction) {
	a.respond(req, tx, sipmsg.StatusOK, "OK")
}

// inCall finds the call of a request inside a dialog, answering it otherwise.
func (a *asteriskClient) inCall(req *sipmsg.Request, tx sipmsg.ServerTransaction) *call {
	c := a.findCall(req)
	if c == nil || !a.fromServer(req) {
		a.respond(req, tx, sipmsg.StatusCallTransactionDoesNotExists, "Call Does Not Exist")
		return nil
	}
	return c
}

// onInfo takes DTMF sent as SIP INFO.
func (a *asteriskClient) onInfo(req *sipmsg.Request, tx sipmsg.ServerTransaction) {
	c := a.inCall(req, tx)
	if c == nil {
		return
	}
	if digit, ok := infoDigit(req); ok {
		c.media.deliverDTMF(digit)
	}
	a.respond(req, tx, sipmsg.StatusOK, "OK")
}

// infoDigit reads application/dtmf-relay ("Signal=5") or application/dtmf.
func infoDigit(req *sipmsg.Request) (byte, bool) {
	header := req.ContentType()
	if header == nil {
		return 0, false
	}
	value := ""
	switch strings.ToLower(header.Value()) {
	case "application/dtmf":
		value = strings.TrimSpace(string(req.Body()))
	case "application/dtmf-relay":
		for line := range strings.SplitSeq(string(req.Body()), "\n") {
			if key, v, ok := strings.Cut(line, "="); ok && strings.EqualFold(strings.TrimSpace(key), "Signal") {
				value = strings.TrimSpace(v)
			}
		}
	}
	value = strings.ToUpper(value)
	if len(value) != 1 || !strings.Contains(dtmfDigits, value) {
		return 0, false
	}
	return value[0], true
}

// onUpdate accepts session refreshes and media changes (RFC 3311).
func (a *asteriskClient) onUpdate(req *sipmsg.Request, tx sipmsg.ServerTransaction) {
	c := a.inCall(req, tx)
	if c == nil {
		return
	}
	var res *sipmsg.Response
	if len(req.Body()) == 0 {
		res = sipmsg.NewResponseFromRequest(req, sipmsg.StatusOK, "OK", nil)
	} else {
		remote, err := parseSDP(req.Body(), c.media.codecs...)
		if err != nil || !c.media.accepts(remote) {
			a.respond(req, tx, sipmsg.StatusNotAcceptableHere, "Not Acceptable Here")
			return
		}
		c.media.setRemote(remote)
		res = sipmsg.NewSDPResponseFromRequest(req, c.answerSDP())
	}
	res.AppendHeader(sipmsg.HeaderClone(&a.dialogs.ContactHDR))
	if err := tx.Respond(res); err != nil {
		a.log.Warn("SIP UPDATE failed", zap.Error(err))
	}
}

// onRefer reports a blind transfer (RFC 3515) on Call.Transfers.
func (a *asteriskClient) onRefer(req *sipmsg.Request, tx sipmsg.ServerTransaction) {
	c := a.inCall(req, tx)
	if c == nil {
		return
	}
	var number string
	if header := req.GetHeader("Refer-To"); header != nil {
		number = referUser(header.Value())
	}
	if !a.config.AllowTransfer || !isDialable(number) {
		a.log.Warn("call transfer refused",
			zap.String("destination", number),
			zap.String("raw_destination", number),
			zap.Bool("transfer_enabled", a.config.AllowTransfer),
			zap.String("entity", "sip_call"))
		a.respond(req, tx, sipmsg.StatusGlobalDecline, "Decline")
		return
	}
	a.log.Info("call transfer requested",
		zap.String("entity", "sip_call"),
		zap.String("destination", number),
		zap.String("raw_destination", number))
	a.respond(req, tx, sipmsg.StatusAccepted, "Accepted")

	// The subscription of the REFER ends right away.
	ctx, cancel := context.WithTimeout(context.Background(), a.config.RequestTimeout)
	defer cancel()
	err := c.inDialog(ctx, sipmsg.NOTIFY, []sipmsg.Header{
		sipmsg.NewHeader("Event", "refer"),
		sipmsg.NewHeader("Subscription-State", "terminated;reason=noresource"),
		sipmsg.NewHeader("Content-Type", "message/sipfrag;version=2.0"),
	}, []byte("SIP/2.0 200 OK\r\n"))
	if err != nil {
		a.log.Warn("SIP NOTIFY failed", zap.Error(err))
	}
	select {
	case c.transfers <- number:
	default:
	}
}

// referUser takes the user of a Refer-To such as "<sip:200@host>".
func referUser(value string) string {
	if _, after, ok := strings.Cut(value, "<"); ok {
		value = after
	}
	_, value, ok := strings.Cut(value, ":")
	user, _, at := strings.Cut(value, "@")
	if !ok || !at {
		return ""
	}
	return user
}

// Close hangs up all calls, unregisters and releases the network resources.
// It returns the joined hang up errors.
func (a *asteriskClient) Close() error {
	a.mu.Lock()
	running := a.running
	a.running = false
	calls := make([]*call, 0, len(a.active))
	for c := range a.active {
		calls = append(calls, c)
	}
	a.mu.Unlock()
	if !running {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), a.config.RequestTimeout)
	defer cancel()

	var errs []error
	var wg sync.WaitGroup
	var errMu sync.Mutex
	for _, c := range calls {
		wg.Go(func() {
			// A call still being dialed has no dialog yet: cancel it and wait
			// for Dial to clean up.
			if c.direction == Outbound && !a.established(c) {
				c.cancel()
				select {
				case <-c.done:
				case <-ctx.Done():
				}
				return
			}
			if err := c.Hangup(ctx); err != nil {
				errMu.Lock()
				defer errMu.Unlock()
				errs = append(errs, err)
			}
		})
	}
	wg.Wait()

	// Stop renewing before unregistering, so it cannot register again.
	a.stop()
	if a.registration != nil {
		a.background.Wait()
		if _, err := a.registration.register(ctx, 0); err != nil {
			a.log.Warn("SIP unregister failed", zap.Error(err))
		}
	}
	a.shutdown()
	return errors.Join(errs...)
}

// established reports whether a call has a dialog.
func (a *asteriskClient) established(c *call) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, other := range a.calls {
		if other == c {
			return true
		}
	}
	return false
}

// shutdown releases the network resources.
func (a *asteriskClient) shutdown() {
	a.mu.Lock()
	a.running = false
	a.mu.Unlock()

	if a.stop != nil {
		a.stop()
	}
	if a.ua != nil {
		a.ua.Close()
	}
	a.background.Wait()
}
