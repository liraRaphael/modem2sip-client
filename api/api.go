/*
File: api.go
Description: HTTP interface that forwards raw AT commands to the modem, with optional
bearer token authentication and protection against browser requests.
Authors: liraRaphael and Claude (AI)
*/

// Package api serves the HTTP interface for raw AT commands.
package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"

	"go.uber.org/zap"

	"github.com/liraRaphael/modem2sip-client/bridge"
	"github.com/liraRaphael/modem2sip-client/modem"
	"github.com/liraRaphael/modem2sip-client/observability"
)

const maxCommand = 1024

// Sender sends one command to the modem and returns its bytes as received.
type Sender func(ctx context.Context, command string) (string, error)

// Handler answers POST /at. The body is one AT command and the response is what
// the modem sent. A non empty token is required as "Authorization: Bearer".
func Handler(send Sender, token string, log *zap.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /at", func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		requestID := observability.RequestID(r)
		w.Header().Set("X-Request-ID", requestID)
		log := log.With(zap.String("request_id", requestID), zap.String("remote", r.RemoteAddr))
		log.Debug("HTTP request received",
			zap.String("method", r.Method),
			zap.String("path", r.URL.Path),
			zap.String("raw_request_uri", r.RequestURI),
			zap.String("raw_authorization", r.Header.Get("Authorization")),
			zap.String("content_type", r.Header.Get("Content-Type")),
			zap.String("user_agent", r.UserAgent()))

		reply := func(status int, body string) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.WriteHeader(status)
			_, err := io.WriteString(w, body)
			fields := []zap.Field{
				zap.Int("status", status),
				zap.Int("bytes", len(body)),
				zap.Duration("duration", time.Since(start)),
				zap.Error(err),
			}
			switch {
			case err != nil:
				log.Error("failed to write HTTP response", fields...)
			case status >= 500:
				log.Error("HTTP response failed", fields...)
			case status >= 400:
				log.Warn("HTTP request rejected", fields...)
			default:
				log.Info("HTTP response sent", fields...)
			}
		}

		// Browsers send Origin: without this, any web page could dial through
		// a server listening on the same machine.
		if r.Header.Get("Origin") != "" {
			reply(http.StatusForbidden, "requests from browsers are not accepted\n")
			return
		}
		given, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if token != "" && subtle.ConstantTimeCompare([]byte(given), []byte(token)) != 1 {
			reply(http.StatusUnauthorized, "missing or invalid token\n")
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxCommand))
		if err != nil {
			reply(http.StatusBadRequest, "could not read the command\n")
			return
		}
		command := strings.TrimSpace(string(body))
		if command == "" || strings.ContainsFunc(command, unicode.IsControl) {
			reply(http.StatusBadRequest, "the body must be one AT command\n")
			return
		}
		upper := strings.ToUpper(strings.ReplaceAll(command, " ", ""))
		for _, voice := range []string{"+VRX", "+VTX", "+VTR"} {
			if strings.Contains(upper, voice) {
				reply(http.StatusBadRequest, voice+" starts binary voice data and is not available over HTTP\n")
				return
			}
		}
		logged := command
		log.Info("AT command accepted", zap.String("command", logged),
			zap.String("raw_command", logged))

		response, err := send(r.Context(), command)
		if logged == command {
			log.Debug("modem command response",
				zap.String("raw_command", logged),
				zap.String("raw_response", response),
				zap.Int("response_bytes", len(response)),
				zap.Error(err))
		}
		switch {
		case err == nil:
			reply(http.StatusOK, response)
		case errors.Is(err, modem.ErrTimeout):
			reply(http.StatusGatewayTimeout, response)
		case errors.Is(err, modem.ErrVoiceActive), errors.Is(err, bridge.ErrLineBusy):
			reply(http.StatusConflict, "a call is using the modem\n")
		case errors.Is(err, bridge.ErrNoModem), errors.Is(err, modem.ErrClosed):
			reply(http.StatusServiceUnavailable, "the modem is not connected\n")
		default:
			log.Warn("AT command failed", zap.Error(err))
			reply(http.StatusBadGateway, "the command failed\n")
		}
	})
	return mux
}
