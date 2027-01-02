/*
File: main.go
Description: Application entry point: builds the logger, modem, SIP client, audio
filters, bridge and HTTP API, and reconnects the modem when it is lost.
Authors: liraRaphael and Claude (AI)
*/

// Command modem2sip connects a phone modem to an Asterisk server. Every
// parameter is read by the config package and handed to its object here.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"go.bug.st/serial"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/liraRaphael/modem2sip-client/api"
	"github.com/liraRaphael/modem2sip-client/at"
	"github.com/liraRaphael/modem2sip-client/bridge"
	"github.com/liraRaphael/modem2sip-client/config"
	"github.com/liraRaphael/modem2sip-client/filter"
	"github.com/liraRaphael/modem2sip-client/modem"
	"github.com/liraRaphael/modem2sip-client/sip"
)

const (
	lineFXO = "fxo"
	lineGSM = "gsm"
)

// main runs the gateway until interrupted, exiting with status 1 on failure.
func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "modem2sip stopped:", err)
		os.Exit(1)
	}
}

// newLogger builds the logger of the whole application.
func newLogger(level, format string) (*zap.Logger, error) {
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

// run starts every component and serves calls until ctx is cancelled. It returns
// startup errors; a modem lost afterwards is reopened instead.
func run(ctx context.Context) error {
	if err := config.GetConfigError(); err != nil {
		return fmt.Errorf("configuration: %w", err)
	}
	cfg := config.GetConfig()

	log, err := newLogger(cfg.LogLevel, cfg.LogFormat)
	if err != nil {
		return err
	}
	defer func() { _ = log.Sync() }()
	defer zap.ReplaceGlobals(log)()
	log.Debug("configuration loaded",
		zap.String("entity", "application"),
		zap.String("log_level", cfg.LogLevel),
		zap.String("log_format", cfg.LogFormat),
		zap.Bool("sip_enabled", cfg.SIPEnabled),
		zap.Bool("http_enabled", cfg.HTTPEnabled),
		zap.String("modem_line_type", cfg.ModemLineType),
		zap.String("raw_modem_port", cfg.ModemPortName),
		zap.String("raw_sip_server", cfg.SIPServer))
	if log.Core().Enabled(zap.DebugLevel) {
		sip.Trace(log.Named("sip.trace"))
	}

	// Both validate their settings before the port is opened.
	audio, err := filterConfig(cfg)
	if err != nil {
		return err
	}
	audio.Echo.Logger = log.Named("filter")
	client, err := newSIPClient(cfg, log)
	if err != nil {
		return err
	}

	open := func() (modem.Modem, error) {
		port, err := modem.Open(cfg.ModemPortName, serialMode(cfg), modemOptions(cfg, log))
		if err != nil {
			return nil, err
		}
		if err := setupModem(cfg, port); err != nil {
			port.Close()
			return nil, fmt.Errorf("set up modem: %w", err)
		}
		return port, nil
	}
	port, err := open()
	if err != nil {
		return err
	}

	if client != nil {
		startCtx, cancel := context.WithTimeout(ctx, cfg.SIPStartTimeout)
		defer cancel()
		if err := client.Start(startCtx); err != nil {
			port.Close()
			return err
		}
		defer func() {
			if err := client.Close(); err != nil {
				log.Warn("failed to close SIP client",
					zap.Error(err),
					zap.String("entity", "sip"))
			}
		}()
	} else {
		log.Info("SIP bridge disabled",
			zap.String("entity", "application"))
		if !cfg.HTTPEnabled {
			log.Warn("SIP and HTTP interfaces disabled",
				zap.String("entity", "application"))
		}
	}

	audio.DisableEchoCanceller = audio.DisableEchoCanceller || strings.EqualFold(cfg.CallDuplex, "half")
	b := bridge.New(bridgeConfig(cfg), client, func() filter.Call { return filter.NewCall(audio) }, log.Named("bridge"))

	if cfg.HTTPEnabled {
		stop, err := serveHTTP(cfg, b, log.Named("http"))
		if err != nil {
			port.Close()
			return err
		}
		defer stop()
	}

	log.Info("application started",
		zap.String("entity", "application"),
		zap.String("modem_port", cfg.ModemPortName),
		zap.Bool("sip_enabled", cfg.SIPEnabled),
		zap.String("server", cfg.SIPServer), zap.Bool("http", cfg.HTTPEnabled))
	for {
		if port != nil {
			err := b.Serve(ctx, port)
			if closeErr := port.Close(); closeErr != nil {
				log.Debug("modem close failed", zap.Error(closeErr))
			}
			port = nil
			if err == nil {
				return nil
			}
			log.Warn("modem disconnected; reconnecting",
				zap.Error(err),
				zap.Duration("retry_in", cfg.ModemReconnectDelay),
				zap.String("entity", "modem"))
		}
		b.Offline(ctx, cfg.ModemReconnectDelay)
		if ctx.Err() != nil {
			return nil
		}
		if port, err = open(); err != nil {
			log.Warn("modem reconnection failed",
				zap.Error(err),
				zap.String("entity", "modem"))
			port = nil
			continue
		}
		log.Info("modem reconnected",
			zap.String("entity", "modem"))
	}
}

// newSIPClient builds the SIP client, or returns nil when SIP is disabled, in
// which case the SIP settings are not checked.
func newSIPClient(cfg *config.Data, log *zap.Logger) (sip.Client, error) {
	if !cfg.SIPEnabled {
		return nil, nil
	}
	settings, err := sipConfig(cfg)
	if err != nil {
		return nil, err
	}
	return sip.NewClient(settings, log.Named("sip"))
}

// serveHTTP starts the raw command API and returns how to stop it.
func serveHTTP(cfg *config.Data, b *bridge.Bridge, log *zap.Logger) (func(), error) {
	address := net.JoinHostPort(cfg.HTTPHost, strconv.Itoa(cfg.HTTPPort))
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, fmt.Errorf("HTTP API: %w", err)
	}
	if ip := net.ParseIP(cfg.HTTPHost); cfg.HTTPToken == "" && cfg.HTTPHost != "localhost" && (ip == nil || !ip.IsLoopback()) {
		log.Warn("HTTP API exposed without authentication",
			zap.String("entity", "http_server"),
			zap.String("address", address))
	}
	server := &http.Server{
		Handler:           api.Handler(b.Raw, cfg.HTTPToken, log),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		ErrorLog:          zap.NewStdLog(log),
	}
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("HTTP server stopped", zap.Error(err))
		}
	}()
	log.Info("HTTP API started",
		zap.String("entity", "http_server"),
		zap.String("address", listener.Addr().String()))
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			log.Warn("HTTP shutdown failed", zap.Error(err))
		}
	}, nil
}

// bridgeConfig maps the application configuration to the call bridge settings.
func bridgeConfig(cfg *config.Data) bridge.Config {
	format := filter.PCM16
	switch strings.ToLower(cfg.AudioFormat) {
	case "pcmu8":
		format = filter.PCMU8
	case "pcms8":
		format = filter.PCMS8
	}
	return bridge.Config{
		GSM:           strings.EqualFold(cfg.ModemLineType, lineGSM),
		Extension:     cfg.CallExtension,
		CallerIDWait:  cfg.CallCallerIDWait,
		RingTimeout:   cfg.CallRingTimeout,
		DialDelay:     cfg.CallDialDelay,
		Format:        format,
		HalfDuplex:    strings.EqualFold(cfg.CallDuplex, "half"),
		HalfThreshold: cfg.CallHalfThreshold,
		HalfHang:      cfg.CallHalfHang,
		SilenceHangup: cfg.CallSilenceHangup,
		EarlyMedia:    cfg.CallEarlyMedia,
		DTMFDuration:  cfg.SIPDTMFDuration,
		DTMFLevel:     cfg.CallDTMFLevel,

		VoiceSetup: func(line at.ATFixedLine) error { return runSteps(voiceSteps(cfg, line)) },

		MaxDuration:      cfg.CallMaxDuration,
		UnderrunRepeats:  cfg.CallUnderrunRepeats,
		AnswerAfterRings: cfg.CallAnswerAfterRings,

		Recording:    cfg.CallRecordEnabled,
		RecordPath:   cfg.CallRecordPath,
		RecordStereo: cfg.CallRecordStereo,

		Tones: bridge.ToneConfig{
			ReferenceHz: cfg.CallToneReferenceHz,
			Tempo:       cfg.CallToneBPM,
			Level:       cfg.CallToneLevel,
			DialOn:      cfg.CallDialToneOnBeats,
			DialOff:     cfg.CallDialToneOffBeats,
			BusyOn:      cfg.CallBusyToneOnBeats,
			BusyOff:     cfg.CallBusyToneOffBeats,
			BusyFor:     cfg.CallBusyToneDuration,
		},

		IVRExtension:  cfg.CallIVRExtension,
		IVRMin:        cfg.CallIVRMinNumber,
		IVRMax:        cfg.CallIVRMaxNumber,
		IVRMaxDigits:  cfg.CallIVRMaxDigits,
		IVRTerminator: firstByte(cfg.CallIVRTerminator),
		IVRTimeout:    cfg.CallIVRTimeout,

		LineDial:        cfg.CallLineDial,
		LineDialPrefix:  cfg.CallLineDialPrefix,
		LineDialDigits:  cfg.CallLineDialDigits,
		LineDialTimeout: cfg.CallLineDialTimeout,
	}
}

// firstByte returns the first byte of s, or zero when s is empty.
func firstByte(s string) byte {
	if s == "" {
		return 0
	}
	return s[0]
}

// serialMode maps the configuration to the serial port parameters.
func serialMode(cfg *config.Data) *serial.Mode {
	return &serial.Mode{
		BaudRate: int(cfg.ModemBaudRate),
		DataBits: int(cfg.ModemDataBits),
		Parity:   serial.Parity(cfg.ModemParity),
		StopBits: serial.StopBits(cfg.ModemStopBits),
	}
}

// modemOptions maps the configuration to the modem driver options.
func modemOptions(cfg *config.Data, log *zap.Logger) modem.Options {
	return modem.Options{
		Logger:         log.Named("modem"),
		EventsBuffer:   cfg.ModemEventsBufferSize,
		CommandTimeout: cfg.ModemCommandTimeout,
		CallTimeout:    cfg.ModemCallTimeout,
		ReadTimeout:    cfg.ModemReadTimeout,
		ReadBufferSize: cfg.ModemReadBufferSize,
	}
}

// setupModem prepares the modem for calls, according to its line type.
// Every optional MODEM_* setting is sent only when it is enabled: a negative
// value (-1) or an empty country code means the AT command is never sent, so
// the modem keeps its own value. AT+FCLASS=8, ATE0 and ATZ (MODEM_RESET) are
// always part of the setup.
func setupModem(cfg *config.Data, m modem.Modem) error {
	var (
		commands at.ATGeneric
		steps    []func() error
	)
	add := func(step func() error) { steps = append(steps, step) }

	switch strings.ToLower(cfg.ModemLineType) {
	case lineFXO:
		line := at.NewATFixedLine(m)
		commands = line
		// The country goes first, outside voice class.
		if cfg.ModemCountryCode != "" {
			add(func() error { return line.SetCountryCode(cfg.ModemCountryCode) })
		}
		add(line.SetVoiceMode)
		add(func() error { return line.SetCallerID(cfg.ModemCallerID) })
		steps = append(steps, voiceSteps(cfg, line)...)
	case lineGSM:
		line := at.NewATGsm(m)
		commands = line
		if cfg.ModemPIN != "" {
			add(func() error { return unlockSIM(line, cfg.ModemPIN) })
		}
		add(func() error { return line.SetCallerID(cfg.ModemCallerID) })
	default:
		return fmt.Errorf("invalid MODEM_LINE_TYPE %q", cfg.ModemLineType)
	}

	base := []func() error{func() error { return commands.SetEcho(false) }}
	if cfg.ModemReset {
		// First, as it brings the echo back.
		base = append([]func() error{commands.Reset}, base...)
	}
	steps = append(base, steps...)
	// A negative value leaves the modem's auto answer setting alone.
	if cfg.ModemAutoAnswerRings >= 0 {
		add(func() error { return commands.SetAutoAnswer(cfg.ModemAutoAnswerRings) })
	}
	for command := range strings.SplitSeq(cfg.ModemInitCommands, "|") {
		if command = strings.TrimSpace(command); command != "" {
			add(func() error {
				_, err := commands.Send(command)
				return err
			})
		}
	}

	for i, step := range steps {
		zap.L().Debug("modem setup step",
			zap.Int("step", i+1),
			zap.Int("of", len(steps)),
			zap.String("raw_step", fmt.Sprintf("step=%d/%d", i+1, len(steps))))
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// voiceSteps lists the enabled voice mode settings of a fixed line modem. They
// are sent at startup and again before each call.
func voiceSteps(cfg *config.Data, line at.ATFixedLine) []func() error {
	var steps []func() error
	add := func(step func() error) { steps = append(steps, step) }
	if cfg.ModemSilenceEnabled && cfg.ModemSilenceMode >= 0 {
		interval := 0
		if cfg.ModemSilenceDetection {
			interval = cfg.ModemSilenceInterval
		}
		add(func() error { return line.SetSilenceDetection(cfg.ModemSilenceMode, interval) })
	}
	if cfg.ModemVoiceDTMFDuration >= 0 {
		add(func() error { return line.SetDTMFDuration(cfg.ModemVoiceDTMFDuration) })
	}
	if cfg.ModemVoiceRxGain >= 0 {
		add(func() error { return line.SetRxGain(cfg.ModemVoiceRxGain) })
	}
	if cfg.ModemVoiceTxGain >= 0 {
		add(func() error { return line.SetTxGain(cfg.ModemVoiceTxGain) })
	}
	if cfg.ModemVoiceCodec >= 0 {
		add(func() error { return line.SetVoiceCodec(cfg.ModemVoiceCodec, cfg.ModemVoiceSampleRate) })
	}
	return steps
}

// runSteps runs every step, even after one fails, and returns all the errors.
func runSteps(steps []func() error) error {
	var errs []error
	for _, step := range steps {
		errs = append(errs, step())
	}
	return errors.Join(errs...)
}

// unlockSIM enters the PIN only when the SIM asks for it, since wrong attempts
// block the card.
func unlockSIM(line at.ATGsm, pin string) error {
	status, err := line.PINStatus()
	if err != nil {
		return err
	}
	if !strings.Contains(status+"\n", "+CPIN: SIM PIN\n") {
		return nil
	}
	return line.EnterPIN(pin)
}

// sipTLS builds the TLS settings, loading the optional CA and client
// certificate files.
func sipTLS(cfg *config.Data) (*tls.Config, error) {
	settings := &tls.Config{ServerName: cfg.SIPTLSServerName, InsecureSkipVerify: cfg.SIPTLSInsecure}
	if cfg.SIPTLSCA != "" {
		pem, err := os.ReadFile(cfg.SIPTLSCA)
		if err != nil {
			return nil, fmt.Errorf("SIP_TLS_CA: %w", err)
		}
		settings.RootCAs = x509.NewCertPool()
		if !settings.RootCAs.AppendCertsFromPEM(pem) {
			return nil, errors.New("SIP_TLS_CA: no certificate found")
		}
	}
	if cfg.SIPTLSCert != "" {
		certificate, err := tls.LoadX509KeyPair(cfg.SIPTLSCert, cfg.SIPTLSKey)
		if err != nil {
			return nil, fmt.Errorf("SIP_TLS_CERT: %w", err)
		}
		settings.Certificates = []tls.Certificate{certificate}
	}
	return settings, nil
}

// sipConfig maps the configuration to the SIP client settings, with TLS only
// for the tls transport.
func sipConfig(cfg *config.Data) (sip.Config, error) {
	var codecs []string
	if cfg.SIPCodecs != "" {
		codecs = strings.Split(cfg.SIPCodecs, ",")
	}
	var tlsSettings *tls.Config
	if strings.EqualFold(cfg.SIPTransport, sip.TransportTLS) {
		var err error
		if tlsSettings, err = sipTLS(cfg); err != nil {
			return sip.Config{}, err
		}
	}
	return sip.Config{
		TLS:                 tlsSettings,
		SRTP:                cfg.SIPSRTP,
		SymmetricRTP:        cfg.SIPRTPSymmetric,
		AllowTransfer:       cfg.CallTransferEnabled,
		Server:              cfg.SIPServer,
		Transport:           cfg.SIPTransport,
		Username:            cfg.SIPUsername,
		Password:            cfg.SIPPassword,
		UserAgent:           cfg.SIPUserAgent,
		LocalIP:             cfg.SIPLocalIP,
		LocalPort:           cfg.SIPLocalPort,
		RTPPortMin:          cfg.SIPRTPPortMin,
		RTPPortMax:          cfg.SIPRTPPortMax,
		DisableRegistration: !cfg.SIPRegister,
		RegisterExpiry:      cfg.SIPRegisterExpiry,
		RegisterRetry:       cfg.SIPRegisterRetry,
		RequestTimeout:      cfg.SIPRequestTimeout,
		RingTimeout:         cfg.SIPRingTimeout,
		IncomingBuffer:      cfg.SIPIncomingBufferSize,
		Codecs:              codecs,
		JitterBuffer:        cfg.SIPJitterBuffer,
		SendAhead:           cfg.SIPSendAhead,
		DTMFDuration:        cfg.SIPDTMFDuration,
		DTMFVolume:          cfg.SIPDTMFVolume,
		DTMFPayload:         cfg.SIPDTMFPayload,
		DTMFBuffer:          cfg.SIPDTMFBufferSize,
	}, nil
}

// filterConfig maps the configuration to the audio filter settings. It rejects
// an unknown AUDIO_FORMAT.
func filterConfig(cfg *config.Data) (filter.Config, error) {
	// The bridge converts the modem audio, so the filters always get PCM16.
	switch strings.ToLower(cfg.AudioFormat) {
	case "pcm16", "pcmu8", "pcms8":
	default:
		return filter.Config{}, fmt.Errorf("invalid AUDIO_FORMAT %q", cfg.AudioFormat)
	}

	return filter.Config{
		Format:         filter.PCM16,
		FrameDuration:  cfg.AudioFrameDuration,
		HighPassCutoff: cfg.AudioHighPassCutoff,
		Echo: filter.EchoConfig{
			Delay:     cfg.EchoDelay,
			AutoDelay: cfg.EchoAuto,
			MaxDelay:  cfg.EchoMaxDelay,
			Suppress:  cfg.EchoSuppress,
			Tail:      cfg.EchoTail,
			Step:      cfg.EchoStep,
			Backlog:   cfg.EchoBacklog,
		},
		Noise: filter.NoiseConfig{
			GainFloor: cfg.NoiseGainFloor,
			Bias:      cfg.NoiseBias,
			Window:    cfg.NoiseWindow,
			KeepTones: cfg.NoiseKeepTones,
		},
		Gain: filter.GainConfig{
			Target:  cfg.GainTarget,
			Gate:    cfg.GainGate,
			Min:     cfg.GainMin,
			Max:     cfg.GainMax,
			Attack:  cfg.GainAttack,
			Release: cfg.GainRelease,
			Knee:    cfg.GainKnee,
		},
		DisableEchoCanceller:  !cfg.EchoEnabled,
		DisableNoiseReduction: !cfg.NoiseEnabled,
		DisableGainControl:    !cfg.GainEnabled,
	}, nil
}
