/*
File: trace.go
Description: Logs SIP messages for debugging, with passwords and keys redacted.
Authors: liraRaphael and Claude (AI)
*/

package sip

import (
	"regexp"
	"strings"

	sipmsg "github.com/emiago/sipgo/sip"
	"go.uber.org/zap"
)

var secrets = regexp.MustCompile(`(response="|inline:)[^"\s|]+`)

// tracer forwards the SIP library traces to a zap logger.
type tracer struct{ log *zap.Logger }

// trace logs one message at debug level, redacting digest responses and SRTP keys.
func (t tracer) trace(direction, transport, local, remote string, message []byte) {
	firstLine := strings.SplitN(string(message), "\r\n", 2)[0]
	firstLine = secrets.ReplaceAllString(firstLine, "${1}[redacted]")
	t.log.Debug("SIP message "+direction,
		zap.String("transport", transport),
		zap.String("local", local),
		zap.String("remote", remote),
		zap.String("first_line", firstLine))
}

// SIPTraceRead logs a received SIP message.
func (t tracer) SIPTraceRead(transport, local, remote string, message []byte) {
	t.trace("received", transport, local, remote, message)
}

// SIPTraceWrite logs a sent SIP message.
func (t tracer) SIPTraceWrite(transport, local, remote string, message []byte) {
	t.trace("sent", transport, local, remote, message)
}

// Trace logs every SIP message at debug level, with passwords and keys hidden.
// It is global to the SIP library: call it once, before starting a client.
func Trace(log *zap.Logger) {
	sipmsg.SIPDebugTracer(tracer{log})
	sipmsg.SIPDebug = true
}
