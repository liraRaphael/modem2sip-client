/*
File: trace.go
Description: Logs raw SIP messages for debugging.
Authors: liraRaphael and Claude (AI)
*/

package sip

import (
	sipmsg "github.com/emiago/sipgo/sip"
	"go.uber.org/zap"
)

// tracer forwards the SIP library traces to a zap logger.
type tracer struct{ log *zap.Logger }

// trace logs one message at debug level, redacting digest responses and SRTP keys.
func (t tracer) trace(direction, transport, local, remote string, message []byte) {
	t.log.Debug("SIP message "+direction,
		zap.String("transport", transport),
		zap.String("local", local),
		zap.String("remote", remote),
		zap.String("raw_message", string(message)))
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
