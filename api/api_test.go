/*
File: api_test.go
Description: Tests for the raw AT command HTTP handler.
Authors: liraRaphael and Claude (AI)
*/

package api

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"go.uber.org/zap"

	"github.com/liraRaphael/modem2sip-client/modem"
)

// TestHandler verifies the status and body returned for accepted, rejected and failed commands.
func TestHandler(t *testing.T) {
	send := func(_ context.Context, command string) (string, error) {
		switch command {
		case "AT+SLOW":
			return "AT+SL", modem.ErrTimeout
		case "ATH":
			return "", modem.ErrVoiceActive
		}
		return "\r\nOK\r\n", nil
	}
	server := Handler(send, "secret", zap.NewNop())

	tests := []struct {
		method, body, token, origin string
		status                      int
		response                    string
	}{
		{"POST", "ATI\r\n", "secret", "", 200, "\r\nOK\r\n"},
		{"POST", "AT+SLOW", "secret", "", 504, "AT+SL"},
		{"POST", "ATH", "secret", "", 409, ""},
		{"POST", "ATI", "wrong", "", 401, ""},
		{"POST", "ATI", "secret", "http://evil", 403, ""},
		{"POST", "AT\rATD1", "secret", "", 400, ""},
		{"POST", "AT+ VTR", "secret", "", 400, ""},
		{"GET", "", "secret", "", 405, ""},
	}
	for _, test := range tests {
		r := httptest.NewRequest(test.method, "/at", strings.NewReader(test.body))
		r.Header.Set("Authorization", "Bearer "+test.token)
		if test.origin != "" {
			r.Header.Set("Origin", test.origin)
		}
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		if w.Code != test.status || test.response != "" && w.Body.String() != test.response {
			t.Errorf("%s %q: %d %q", test.method, test.body, w.Code, w.Body.String())
		}
	}
}
