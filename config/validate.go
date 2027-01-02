/*
File: validate.go
Description: Validates the accepted range of every configuration value.
Authors: liraRaphael and Claude (AI)
*/

package config

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// Validate reports every value outside its accepted range. Without it, the
// objects would silently fall back to their defaults.
func (c *Data) Validate() error {
	var errs []error

	number := func(name string, value, lowest, highest float64) {
		if value < lowest || value > highest {
			errs = append(errs, fmt.Errorf("%s must be between %g and %g, got %g", name, lowest, highest, value))
		}
	}
	duration := func(name string, value, lowest, highest time.Duration) {
		if value < lowest || value > highest {
			errs = append(errs, fmt.Errorf("%s must be between %s and %s, got %s", name, lowest, highest, value))
		}
	}
	oneOf := func(name, value string, accepted ...string) {
		for _, option := range accepted {
			if strings.EqualFold(value, option) {
				return
			}
		}
		errs = append(errs, fmt.Errorf("%s must be one of %s, got %q", name, strings.Join(accepted, ", "), value))
	}

	oneOf("LOG_LEVEL", c.LogLevel, "debug", "info", "warn", "error")
	oneOf("LOG_FORMAT", c.LogFormat, "console", "json")
	number("HTTP_PORT", float64(c.HTTPPort), 1, 65535)

	number("MODEM_BAUDRATE", float64(c.ModemBaudRate), 300, 4_000_000)
	number("MODEM_DATABITS", float64(c.ModemDataBits), 5, 8)
	number("MODEM_PARITY", float64(c.ModemParity), 0, 4)
	number("MODEM_STOPBITS", float64(c.ModemStopBits), 0, 2)
	number("MODEM_EVENTS_BUFFER_SIZE", float64(c.ModemEventsBufferSize), 1, 1<<20)
	number("MODEM_READ_BUFFER_SIZE", float64(c.ModemReadBufferSize), 16, 1<<16)
	duration("MODEM_READ_TIMEOUT", c.ModemReadTimeout, 10*time.Millisecond, 10*time.Second)
	duration("MODEM_COMMAND_TIMEOUT", c.ModemCommandTimeout, 100*time.Millisecond, 5*time.Minute)
	duration("MODEM_CALL_TIMEOUT", c.ModemCallTimeout, time.Second, 10*time.Minute)
	duration("MODEM_RECONNECT_DELAY", c.ModemReconnectDelay, 100*time.Millisecond, 10*time.Minute)
	oneOf("MODEM_LINE_TYPE", c.ModemLineType, "fxo", "gsm")
	number("MODEM_AUTO_ANSWER_RINGS", float64(c.ModemAutoAnswerRings), -1, 255)
	number("MODEM_VOICE_CODEC", float64(c.ModemVoiceCodec), -1, 255)
	if c.ModemVoiceSampleRate != 8000 {
		errs = append(errs, fmt.Errorf("MODEM_VOICE_SAMPLE_RATE must be 8000, got %d", c.ModemVoiceSampleRate))
	}
	if c.ModemCountryCode != "" && (len(c.ModemCountryCode) != 2 || strings.Trim(strings.ToUpper(c.ModemCountryCode), "0123456789ABCDEF") != "") {
		errs = append(errs, fmt.Errorf("MODEM_COUNTRY_CODE must be two hex digits, got %q", c.ModemCountryCode))
	}
	number("MODEM_SILENCE_MODE", float64(c.ModemSilenceMode), -1, 255)
	number("MODEM_SILENCE_INTERVAL", float64(c.ModemSilenceInterval), 0, 255)
	number("MODEM_VOICE_RX_GAIN", float64(c.ModemVoiceRxGain), -1, 255)
	number("MODEM_VOICE_TX_GAIN", float64(c.ModemVoiceTxGain), -1, 255)
	number("MODEM_VOICE_DTMF_DURATION", float64(c.ModemVoiceDTMFDuration), -1, 255)

	if c.CallExtension == "" {
		errs = append(errs, errors.New("CALL_EXTENSION cannot be empty"))
	}
	duration("CALL_CALLERID_WAIT", c.CallCallerIDWait, 0, 30*time.Second)
	duration("CALL_RING_TIMEOUT", c.CallRingTimeout, 2*time.Second, time.Minute)
	duration("CALL_DIAL_DELAY", c.CallDialDelay, 0, 30*time.Second)
	oneOf("CALL_DUPLEX", c.CallDuplex, "full", "half")
	number("CALL_HALF_THRESHOLD", c.CallHalfThreshold, 1, 32767)
	duration("CALL_HALF_HANG", c.CallHalfHang, 100*time.Millisecond, 10*time.Second)
	number("CALL_DTMF_LEVEL", c.CallDTMFLevel, 100, 16000)

	if c.CallRecordEnabled && c.CallRecordPath == "" {
		errs = append(errs, errors.New("CALL_RECORD_PATH cannot be empty when CALL_RECORD_ENABLE is true"))
	}
	number("CALL_TONE_REFERENCE_HZ", c.CallToneReferenceHz, 200, 1000)
	number("CALL_TONE_BPM", c.CallToneBPM, 20, 300)
	number("CALL_TONE_LEVEL", c.CallToneLevel, 100, 16000)
	number("CALL_DIAL_TONE_ON_BEATS", c.CallDialToneOnBeats, 0.0625, 16)
	number("CALL_DIAL_TONE_OFF_BEATS", c.CallDialToneOffBeats, 0, 16)
	number("CALL_BUSY_TONE_ON_BEATS", c.CallBusyToneOnBeats, 0.0625, 16)
	number("CALL_BUSY_TONE_OFF_BEATS", c.CallBusyToneOffBeats, 0, 16)
	duration("CALL_BUSY_TONE_DURATION", c.CallBusyToneDuration, 0, time.Minute)
	number("CALL_BUSY_CONFIRMS", float64(c.CallBusyConfirms), 1, 10)
	duration("CALL_BUSY_WINDOW", c.CallBusyWindow, 500*time.Millisecond, time.Minute)

	number("CALL_IVR_MIN_NUMBER", float64(c.CallIVRMinNumber), 0, math.MaxInt32)
	number("CALL_IVR_MAX_NUMBER", float64(c.CallIVRMaxNumber), float64(c.CallIVRMinNumber), math.MaxInt32)
	number("CALL_IVR_MAX_DIGITS", float64(c.CallIVRMaxDigits), 1, 20)
	oneOf("CALL_IVR_TERMINATOR", c.CallIVRTerminator, "#", "*")
	duration("CALL_IVR_TIMEOUT", c.CallIVRTimeout, time.Second, 2*time.Minute)

	if strings.Trim(c.CallLineDialPrefix, "0123456789") != "" {
		errs = append(errs, fmt.Errorf("CALL_LINE_DIAL_PREFIX must hold only digits, got %q", c.CallLineDialPrefix))
	}
	number("CALL_LINE_DIAL_DIGITS", float64(c.CallLineDialDigits), float64(len(c.CallLineDialPrefix)+1), 20)
	duration("CALL_LINE_DIAL_TIMEOUT", c.CallLineDialTimeout, time.Second, 2*time.Minute)
	if c.CallLineDial && !strings.EqualFold(c.CallDuplex, "full") {
		errs = append(errs, errors.New("CALL_LINE_DIAL_ENABLED needs CALL_DUPLEX=full"))
	}

	number("CALL_ANSWER_AFTER_RINGS", float64(c.CallAnswerAfterRings), 0, 20)
	duration("CALL_MAX_DURATION", c.CallMaxDuration, 0, 24*time.Hour)
	number("CALL_UNDERRUN_REPEATS", float64(c.CallUnderrunRepeats), 0, 10)

	oneOf("SIP_TRANSPORT", c.SIPTransport, "udp", "tcp", "tls")
	number("SIP_LOCAL_PORT", float64(c.SIPLocalPort), 0, 65535)
	number("SIP_RTP_PORT_MIN", float64(c.SIPRTPPortMin), 0, 65535)
	number("SIP_RTP_PORT_MAX", float64(c.SIPRTPPortMax), float64(c.SIPRTPPortMin), 65535)
	duration("SIP_REGISTER_EXPIRY", c.SIPRegisterExpiry, 10*time.Second, 24*time.Hour)
	duration("SIP_REGISTER_RETRY", c.SIPRegisterRetry, time.Second, time.Hour)
	duration("SIP_START_TIMEOUT", c.SIPStartTimeout, time.Second, 10*time.Minute)
	duration("SIP_REQUEST_TIMEOUT", c.SIPRequestTimeout, time.Second, 5*time.Minute)
	duration("SIP_RING_TIMEOUT", c.SIPRingTimeout, time.Second, 10*time.Minute)
	number("SIP_INCOMING_BUFFER_SIZE", float64(c.SIPIncomingBufferSize), 1, 1024)
	duration("SIP_JITTER_BUFFER", c.SIPJitterBuffer, 20*time.Millisecond, 2*time.Second)
	duration("SIP_SEND_AHEAD", c.SIPSendAhead, 0, time.Second)
	duration("SIP_DTMF_DURATION", c.SIPDTMFDuration, 40*time.Millisecond, 8*time.Second)
	number("SIP_DTMF_VOLUME", float64(c.SIPDTMFVolume), 1, 63)
	number("SIP_DTMF_PAYLOAD", float64(c.SIPDTMFPayload), 96, 127)
	number("SIP_DTMF_BUFFER_SIZE", float64(c.SIPDTMFBufferSize), 1, 1024)
	if (c.SIPTLSCert == "") != (c.SIPTLSKey == "") {
		errs = append(errs, errors.New("SIP_TLS_CERT and SIP_TLS_KEY must be set together"))
	}

	oneOf("AUDIO_FORMAT", c.AudioFormat, "pcmu8", "pcms8", "pcm16")
	duration("AUDIO_FRAME_DURATION", c.AudioFrameDuration, 5*time.Millisecond, 200*time.Millisecond)
	number("AUDIO_HIGHPASS_CUTOFF", c.AudioHighPassCutoff, 1, 3999)
	duration("ECHO_DELAY", c.EchoDelay, 0, 2*time.Second)
	duration("ECHO_MAX_DELAY", c.EchoMaxDelay, 0, 2*time.Second)
	duration("ECHO_TAIL", c.EchoTail, time.Millisecond, 500*time.Millisecond)
	number("ECHO_STEP", c.EchoStep, 0.001, 1.999)
	duration("ECHO_BACKLOG", c.EchoBacklog, 20*time.Millisecond, 10*time.Second)
	number("NOISE_GAIN_FLOOR", c.NoiseGainFloor, 0.001, 1)
	number("NOISE_BIAS", c.NoiseBias, 0.1, 100)
	duration("NOISE_WINDOW", c.NoiseWindow, 100*time.Millisecond, 30*time.Second)
	number("GAIN_TARGET", c.GainTarget, 1, 32767)
	number("GAIN_GATE", c.GainGate, 1, 32767)
	number("GAIN_MIN", c.GainMin, 0.01, 100)
	number("GAIN_MAX", c.GainMax, c.GainMin, 100)
	number("GAIN_ATTACK", c.GainAttack, 0.000001, 1)
	number("GAIN_RELEASE", c.GainRelease, 0.000001, 1)
	number("GAIN_KNEE", c.GainKnee, 1, 32766)

	return errors.Join(errs...)
}
