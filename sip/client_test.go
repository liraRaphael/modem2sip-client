/*
File: client_test.go
Description: Tests of the SIP client against a fake Asterisk server: registration, inbound and outbound calls,
audio and DTMF.
Authors: liraRaphael and Claude (AI)
*/

package sip

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	sipmsg "github.com/emiago/sipgo/sip"
	"github.com/icholy/digest"
	"go.uber.org/zap"
)

const (
	testIP      = "127.0.0.1"
	payloadDTMF = 101
)

// fakeAsterisk challenges for a password, registers and takes or places calls.
type fakeAsterisk struct {
	t       *testing.T
	address string
	client  *sipgo.Client
	dialogs sipgo.DialogUA
	media   *media
	contact chan sipmsg.Uri
	expires chan string
	byes    chan struct{}
	cancels chan struct{}
	invites chan *sipmsg.Request
	served  chan *sipgo.DialogServerSession
}

// newFakeAsterisk takes Config fields for SRTP or TLS, shared by both sides.
func newFakeAsterisk(t *testing.T, options ...Config) *fakeAsterisk {
	mode := Config{}
	if len(options) > 0 {
		mode = options[0]
	}
	transport := "udp"
	uaOptions := []sipgo.UserAgentOption{sipgo.WithUserAgent("asterisk")}
	var serverTLS *tls.Config
	if mode.Transport == TransportTLS {
		transport = "tls"
		certificate, err := selfSigned()
		must(t, err)
		serverTLS = &tls.Config{Certificates: []tls.Certificate{certificate}, InsecureSkipVerify: true}
		uaOptions = append(uaOptions, sipgo.WithUserAgenTLSConfig(serverTLS))
	}
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	ua, err := sipgo.NewUA(uaOptions...)
	must(t, err)
	t.Cleanup(func() { ua.Close() })
	server, err := sipgo.NewServer(ua)
	must(t, err)

	probe, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP(testIP)})
	must(t, err)
	address := probe.LocalAddr().String()
	port := probe.LocalAddr().(*net.UDPAddr).Port
	probe.Close()

	client, err := sipgo.NewClient(ua, sipgo.WithClientHostname(testIP),
		sipgo.WithClientPort(port), sipgo.WithClientConnectionAddr(address))
	must(t, err)

	m, err := newMedia(Config{LocalIP: testIP, SRTP: mode.SRTP}, nil)
	must(t, err)
	t.Cleanup(m.close)

	f := &fakeAsterisk{
		t: t, address: address, client: client, media: m,
		dialogs: sipgo.DialogUA{Client: client, ContactHDR: sipmsg.ContactHeader{
			Address: sipmsg.Uri{Scheme: "sip", User: "asterisk", Host: testIP, Port: port},
		}},
		contact: make(chan sipmsg.Uri, 4),
		expires: make(chan string, 4),
		byes:    make(chan struct{}, 4),
		cancels: make(chan struct{}, 4),
		invites: make(chan *sipmsg.Request, 4),
		served:  make(chan *sipgo.DialogServerSession, 4),
	}

	challenge := digest.Challenge{Realm: "asterisk", Nonce: "abc", Algorithm: "MD5"}
	authorized := func(req *sipmsg.Request, tx sipmsg.ServerTransaction) bool {
		if header := req.GetHeader("Authorization"); header != nil {
			got, err := digest.ParseCredentials(header.Value())
			if err == nil {
				want, err := digest.Digest(&challenge, digest.Options{
					Method: req.Method.String(), URI: got.URI, Username: "modem", Password: "secret",
				})
				if err == nil && want.Response == got.Response {
					return true
				}
			}
		}
		res := sipmsg.NewResponseFromRequest(req, 401, "Unauthorized", nil)
		res.AppendHeader(sipmsg.NewHeader("WWW-Authenticate", challenge.String()))
		tx.Respond(res)
		return false
	}

	server.OnRegister(func(req *sipmsg.Request, tx sipmsg.ServerTransaction) {
		if !authorized(req, tx) {
			return
		}
		f.contact <- req.Contact().Address
		f.expires <- req.GetHeader("Expires").Value()
		tx.Respond(sipmsg.NewResponseFromRequest(req, 200, "OK", nil))
	})

	// Extension 100 answers, 486 is busy and 200 keeps ringing.
	server.OnInvite(func(req *sipmsg.Request, tx sipmsg.ServerTransaction) {
		if !authorized(req, tx) {
			return
		}
		dialog, err := f.dialogs.ReadInvite(req, tx)
		if err != nil {
			t.Error(err)
			return
		}
		f.invites <- req
		switch req.Recipient.User {
		case "486":
			dialog.Respond(486, "Busy Here", nil)
		case "200":
			dialog.Respond(180, "Ringing", nil)
			<-dialog.Context().Done()
			f.cancels <- struct{}{}
		default:
			remote, err := parseSDP(req.Body())
			if err != nil {
				t.Error(err)
				return
			}
			f.media.setRemote(remote)
			f.served <- dialog
			if err := dialog.RespondSDP(buildSDP(testIP, f.media.port(), 1, []uint8{remote.codec}, remote.dtmf, f.media.crypto(remote.tag)...)); err != nil {
				t.Error(err)
			}
		}
	})
	server.OnAck(func(req *sipmsg.Request, tx sipmsg.ServerTransaction) {
		select {
		case dialog := <-f.served:
			dialog.ReadAck(req, tx)
			f.served <- dialog
		default:
		}
	})
	server.OnBye(func(req *sipmsg.Request, tx sipmsg.ServerTransaction) {
		tx.Respond(sipmsg.NewResponseFromRequest(req, 200, "OK", nil))
		f.byes <- struct{}{}
	})

	ready := make(chan struct{}, 1)
	listening := context.WithValue(ctx, sipgo.ListenReadyCtxKey, sipgo.ListenReadyCtxValue(ready))
	if transport == "tls" {
		go server.ListenAndServeTLS(listening, transport, address, serverTLS)
	} else {
		go server.ListenAndServe(listening, transport, address)
	}
	receive(t, ready)
	time.Sleep(50 * time.Millisecond)
	return f
}

// must fails the test immediately when err is not nil.
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// receive returns the next value of ch, failing the test after 5 seconds.
func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timed out")
		panic("unreachable")
	}
}

// startClient starts a client registered on the fake server and closes it on cleanup.
func startClient(t *testing.T, f *fakeAsterisk) Client {
	t.Helper()
	client, err := NewClient(Config{Server: f.address, Username: "modem", Password: "secret", LocalIP: testIP},
		zap.NewNop())
	must(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	must(t, client.Start(ctx))
	t.Cleanup(func() { client.Close() })
	return client
}

// checkAudio sends a tone one way and waits for it on the other side.
func checkAudio(t *testing.T, from io.Writer, to io.Reader) {
	t.Helper()
	tone := make([]byte, 320*10)
	for i := 0; i < len(tone); i += 2 {
		binary.LittleEndian.PutUint16(tone[i:], 8000)
	}
	go from.Write(tone)

	frame := make([]byte, 320)
	for range 50 {
		_, err := io.ReadFull(to, frame)
		must(t, err)
		if v := int16(binary.LittleEndian.Uint16(frame)); v > 7500 && v < 8500 {
			return
		}
	}
	t.Fatal("tone not received")
}

// checkEnded waits for the call to end and verifies that reading and writing fail.
func checkEnded(t *testing.T, call Call) {
	t.Helper()
	receive(t, call.Done())
	if _, err := call.Read(make([]byte, 320)); err != io.EOF {
		t.Errorf("Read after end: %v", err)
	}
	if _, err := call.Write(make([]byte, 320)); !errors.Is(err, ErrCallEnded) {
		t.Errorf("Write after end: %v", err)
	}
}

// TestRegistration verifies registration and the unregister sent on Close.
func TestRegistration(t *testing.T) {
	f := newFakeAsterisk(t)
	client := startClient(t, f)
	if got := receive(t, f.expires); got != "300" {
		t.Errorf("Expires = %s", got)
	}
	must(t, client.Close())
	if got := receive(t, f.expires); got != "0" {
		t.Errorf("Expires on close = %s", got)
	}
}

// TestWrongPassword verifies that Start fails with a wrong password.
func TestWrongPassword(t *testing.T) {
	f := newFakeAsterisk(t)
	client, err := NewClient(Config{Server: f.address, Username: "modem", Password: "no", LocalIP: testIP},
		zap.NewNop())
	must(t, err)
	if err := client.Start(context.Background()); err == nil {
		t.Fatal("registered with a wrong password")
	}
}

// TestOutboundCall verifies identity headers, audio, DTMF and hang up of a dialed call.
func TestOutboundCall(t *testing.T) {
	f := newFakeAsterisk(t)
	client := startClient(t, f)

	call, err := client.Dial(context.Background(), "100", DialOptions{CallerID: "5511999", CallerName: "Ana"})
	must(t, err)
	invite := receive(t, f.invites)
	if from := invite.From(); from.Address.User != "modem" || from.DisplayName != "Ana" {
		t.Errorf("From = %s", from.Value())
	}
	if identity := invite.GetHeader("P-Asserted-Identity"); identity == nil {
		t.Error("no caller identity")
	}

	checkAudio(t, call, f.media)
	checkAudio(t, f.media, call)
	must(t, call.SendDTMF('5'))
	if got := receive(t, f.media.DTMF()); got != '5' {
		t.Errorf("DTMF sent = %c", got)
	}
	must(t, f.media.SendDTMF('#'))
	if got := receive(t, call.DTMF()); got != '#' {
		t.Errorf("DTMF received = %c", got)
	}

	must(t, call.Hangup(context.Background()))
	receive(t, f.byes)
	checkEnded(t, call)
}

// TestOutboundRefusedAndCanceled verifies busy, canceled and closed-while-ringing outbound calls.
func TestOutboundRefusedAndCanceled(t *testing.T) {
	f := newFakeAsterisk(t)
	client := startClient(t, f)

	_, err := client.Dial(context.Background(), "486", DialOptions{})
	var rejected *RejectedError
	if !errors.As(err, &rejected) || rejected.Status != 486 {
		t.Fatalf("Dial busy: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := client.Dial(ctx, "200", DialOptions{}); err == nil {
		t.Fatal("canceled Dial succeeded")
	}
	receive(t, f.cancels)

	// Close must also give up a call still ringing.
	failed := make(chan error, 1)
	go func() {
		_, err := client.Dial(context.Background(), "200", DialOptions{})
		failed <- err
	}()
	time.Sleep(300 * time.Millisecond)
	must(t, client.Close())
	if receive(t, failed) == nil {
		t.Fatal("Dial succeeded after Close")
	}
	receive(t, f.cancels)
}

// invite places a call from the fake server to the client.
func (f *fakeAsterisk) invite(ctx context.Context, contact sipmsg.Uri, number string) (*sipgo.DialogClientSession, error) {
	contact.User = number
	offer := buildSDP(testIP, f.media.port(), 1, []uint8{payloadPCMU, payloadPCMA}, payloadDTMF, f.media.crypto("")...)
	dialog, err := f.dialogs.Invite(ctx, contact, offer, sipmsg.NewHeader("Content-Type", "application/sdp"))
	if err != nil {
		return nil, err
	}
	if err := dialog.WaitAnswer(ctx, sipgo.AnswerOptions{}); err != nil {
		return dialog, err
	}
	remote, err := parseSDP(dialog.InviteResponse.Body())
	if err != nil {
		return dialog, err
	}
	f.media.setRemote(remote)
	return dialog, dialog.Ack(ctx)
}

// TestInboundCall verifies answering, audio and remote hang up of an incoming call.
func TestInboundCall(t *testing.T) {
	f := newFakeAsterisk(t)
	client := startClient(t, f)
	contact := receive(t, f.contact)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	answered := make(chan *sipgo.DialogClientSession, 1)
	go func() {
		dialog, err := f.invite(ctx, contact, "11987654321")
		if err != nil {
			t.Error(err)
		}
		answered <- dialog
	}()

	call := receive(t, client.Incoming())
	if call.Number() != "11987654321" || call.Direction() != Inbound {
		t.Errorf("call = %q, %v", call.Number(), call.Direction())
	}
	must(t, call.Answer())
	dialog := receive(t, answered)

	checkAudio(t, call, f.media)
	checkAudio(t, f.media, call)

	must(t, dialog.Bye(ctx))
	checkEnded(t, call)
}

// TestInboundHangupRejectAndCancel verifies local hang up, rejection and caller cancel of incoming calls.
func TestInboundHangupRejectAndCancel(t *testing.T) {
	f := newFakeAsterisk(t)
	client := startClient(t, f)
	contact := receive(t, f.contact)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	result := make(chan error, 1)
	invite := func(ctx context.Context) {
		go func() {
			_, err := f.invite(ctx, contact, "123")
			result <- err
		}()
	}

	invite(ctx)
	call := receive(t, client.Incoming())
	must(t, call.Answer())
	must(t, receive(t, result))
	must(t, call.Hangup(ctx))
	receive(t, f.byes)
	checkEnded(t, call)

	invite(ctx)
	call = receive(t, client.Incoming())
	must(t, call.Reject(486))
	var response *sipgo.ErrDialogResponse
	if err := receive(t, result); !errors.As(err, &response) || response.Res.StatusCode != 486 {
		t.Fatalf("rejected call: %v", err)
	}
	checkEnded(t, call)

	ringing, giveUp := context.WithCancel(ctx)
	invite(ringing)
	call = receive(t, client.Incoming())
	giveUp()
	receive(t, result)
	checkEnded(t, call)
	if call.Answer() == nil {
		t.Error("answered a canceled call")
	}
}
