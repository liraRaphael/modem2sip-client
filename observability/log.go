// Package observability provides common logging-safe identifiers and PII masking.
package observability

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"unicode"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// newLogger builds the logger of the whole application.
func NewLogger(level, format string) (*zap.Logger, error) {
	parsed, err := zapcore.ParseLevel(level)
	if err != nil {
		return nil, fmt.Errorf("invalid LOG_LEVEL %q", level)
	}
	settings := zap.NewProductionConfig()
	settings.Level = zap.NewAtomicLevelAt(parsed)
	settings.Sampling = nil // debugging needs every entry
	settings.EncoderConfig.EncodeTime = zapcore.ISO8601TimeEncoder
	settings.EncoderConfig.EncodeDuration = zapcore.StringDurationEncoder
	if strings.EqualFold(format, "console") {
		settings.Encoding = "console"
		settings.EncoderConfig.EncodeLevel = zapcore.CapitalLevelEncoder
	}
	return settings.Build()
}

// RequestID returns the caller-provided request ID or generates one.
func RequestID(r *http.Request) string {
	requestID := strings.TrimSpace(r.Header.Get("X-Request-ID"))
	if requestID != "" {
		requestID = requestID[:min(len(requestID), 64)]
		return strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' {
				return r
			}
			return '-'
		}, requestID)
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return "unknown"
}

// Phone masks all but the last four digits of a phone number or extension.
func Phone(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	digits := strings.Map(func(r rune) rune {
		if unicode.IsDigit(r) {
			return r
		}
		return -1
	}, value)
	if len(digits) <= 4 {
		return "***" + digits
	}
	return "***" + digits[len(digits)-4:]
}

// Name removes free-form caller names from operational logs.
func Name(value string) bool {
	return strings.TrimSpace(value) != ""
}

// Entity fields for logs associated with a SIP call.
func Call(callID string, rtpPort int) []zap.Field {
	fields := make([]zap.Field, 0, 2)
	if callID != "" {
		fields = append(fields, zap.String("call_id", callID))
	}
	if rtpPort > 0 {
		fields = append(fields, zap.Int("rtp_port", rtpPort))
	}
	return fields
}
