/*
File: config.go
Description: Declares the application parameters and loads them from environment
variables or a .env file.
Authors: liraRaphael and Claude (AI)
*/

package config

import (
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
	"go.bug.st/serial"
)

type (
	// BaudRate is the speed of the modem serial port, in bits per second.
	BaudRate int
	// DataBits is the number of data bits of each serial character.
	DataBits int
	// Parity is the serial port parity mode, as numbered by serial.Parity.
	Parity serial.Parity
	// StopBits is the serial port stop bits mode, as numbered by serial.StopBits.
	StopBits serial.StopBits

	// Data holds every parameter of the application, read from the environment
	// or from a .env file. An empty default means the parameter is optional.
	Data struct {
		LogLevel  string `env:"LOG_LEVEL,info"`     // debug, info, warn or error
		LogFormat string `env:"LOG_FORMAT,console"` // console or json

		// HTTP API for raw AT commands. It listens only on this machine by
		// default, since whoever reaches it can dial on the phone line.
		HTTPEnabled bool   `env:"HTTP_ENABLED,true"`
		HTTPHost    string `env:"HTTP_HOST,127.0.0.1"`
		HTTPPort    int    `env:"HTTP_PORT,8100"`
		HTTPToken   string `env:"HTTP_TOKEN,"` // empty: no authentication

		// Serial port.
		ModemBaudRate BaudRate `env:"MODEM_BAUDRATE,115200"`
		ModemDataBits DataBits `env:"MODEM_DATABITS,8"`
		ModemParity   Parity   `env:"MODEM_PARITY,0"`
		ModemStopBits StopBits `env:"MODEM_STOPBITS,0"`

		ModemPortName string `env:"MODEM_PORTNAME"`

		ModemEventsBufferSize int           `env:"MODEM_EVENTS_BUFFER_SIZE,4096"`
		ModemReadBufferSize   int           `env:"MODEM_READ_BUFFER_SIZE,256"`
		ModemReadTimeout      time.Duration `env:"MODEM_READ_TIMEOUT,200ms"`
		ModemCommandTimeout   time.Duration `env:"MODEM_COMMAND_TIMEOUT,5s"`
		ModemCallTimeout      time.Duration `env:"MODEM_CALL_TIMEOUT,60s"` // ATD and ATA

		// Modem setup.
		ModemLineType        string `env:"MODEM_LINE_TYPE,fxo"` // fxo or gsm
		ModemReset           bool   `env:"MODEM_RESET,true"`
		ModemCallerID        bool   `env:"MODEM_CALLER_ID,true"`
		ModemAutoAnswerRings int    `env:"MODEM_AUTO_ANSWER_RINGS,0"` // ATS0; 0 sends ATS0=0 (auto answer off), -1 does not send it
		ModemVoiceCodec      int    `env:"MODEM_VOICE_CODEC,1"`       // AT+VSM; -1 keeps the modem's
		ModemVoiceSampleRate int    `env:"MODEM_VOICE_SAMPLE_RATE,8000"`
		ModemPIN             string `env:"MODEM_PIN,"` // SIM PIN, gsm only
		// Extra AT commands sent after the setup, separated by "|".
		ModemInitCommands   string        `env:"MODEM_INIT_COMMANDS,"`
		ModemReconnectDelay time.Duration `env:"MODEM_RECONNECT_DELAY,5s"`

		// Voice tuning, sent after the setup. A negative value does not send the command.
		ModemCountryCode       string `env:"MODEM_COUNTRY_CODE,AE"`         // AT+GCI, two hex digits; empty does not send it
		ModemSilenceEnabled    bool   `env:"MODEM_SILENCE_ENABLED,false"`   // intent to use AT+VSD; false never sends it
		ModemSilenceMode       int    `env:"MODEM_SILENCE_MODE,128"`        // AT+VSD sds, sensitivity (0-255); negative does not send AT+VSD
		ModemSilenceDetection  bool   `env:"MODEM_SILENCE_DETECTION,false"` // false sends AT+VSD sdi=0 (long-term silence detection off)
		ModemSilenceInterval   int    `env:"MODEM_SILENCE_INTERVAL,50"`     // AT+VSD sdi, silence interval in tenths of a second (50 = 5.0s)
		ModemVoiceRxGain       int    `env:"MODEM_VOICE_RX_GAIN,128"`       // AT+VGR, gain of the audio from the line
		ModemVoiceTxGain       int    `env:"MODEM_VOICE_TX_GAIN,128"`       // AT+VGT, gain of the audio to the line
		ModemVoiceDTMFDuration int    `env:"MODEM_VOICE_DTMF_DURATION,30"`  // AT+VTD, duration of the DTMF tones the modem detects

		// Call control.
		CallExtension       string        `env:"CALL_EXTENSION,s"`            // Asterisk extension for line calls
		CallCallerIDWait    time.Duration `env:"CALL_CALLERID_WAIT,4s"`       // wait for the caller ID before dialing
		CallRingTimeout     time.Duration `env:"CALL_RING_TIMEOUT,7s"`        // without RING: the caller gave up
		CallDialDelay       time.Duration `env:"CALL_DIAL_DELAY,0s"`          // wait after dialing, before the voice settings and the line are taken
		CallDuplex          string        `env:"CALL_DUPLEX,full"`            // full (AT+VTR) or half (AT+VRX/VTX)
		CallHalfThreshold   float64       `env:"CALL_HALF_THRESHOLD,500"`     // RMS that switches to transmit
		CallHalfHang        time.Duration `env:"CALL_HALF_HANG,600ms"`        // silence that switches back
		CallSilenceHangup   bool          `env:"CALL_SILENCE_HANGUP,false"`   // hang up on <DLE>s
		CallBusyHangup      bool          `env:"CALL_BUSY_HANGUP,true"`       // hang up on <DLE>b (busy), once confirmed
		CallBusyConfirms    int           `env:"CALL_BUSY_CONFIRMS,2"`        // <DLE>b reports needed within CALL_BUSY_WINDOW
		CallBusyWindow      time.Duration `env:"CALL_BUSY_WINDOW,3s"`         // window in which the busy reports are counted
		CallEarlyMedia      bool          `env:"CALL_EARLY_MEDIA,false"`      // answer the line on 183
		CallTransferEnabled bool          `env:"CALL_TRANSFER_ENABLED,false"` // REFER as hook flash
		CallDTMFLevel       float64       `env:"CALL_DTMF_LEVEL,6000"`        // amplitude of each tone

		// Recording of the calls: one WAV file per call, named
		// AAAAMMDD-HHMMSS_origin_to_destination.wav.
		CallRecordEnabled bool   `env:"CALL_RECORD_ENABLE,false"`
		CallRecordPath    string `env:"CALL_RECORD_PATH,recordings"` // directory, created when needed
		CallRecordStereo  bool   `env:"CALL_RECORD_STEREO,true"`     // line on the left, Asterisk on the right; false mixes both

		// Tones played to the caller. They are synthesized from notes: the MIDI
		// number of A4 is 69, the tempo is in beats per minute and the durations
		// in beats. The defaults follow the Brazilian standard: A4 at 425 Hz and
		// 60 BPM, so one beat lasts one second. The dial tone is continuous and
		// the busy tone is 250 ms on and 250 ms off.
		CallToneReferenceHz  float64       `env:"CALL_TONE_REFERENCE_HZ,425"` // frequency of A4
		CallToneBPM          float64       `env:"CALL_TONE_BPM,60"`
		CallToneLevel        float64       `env:"CALL_TONE_LEVEL,8000"` // peak amplitude
		CallDialToneOnBeats  float64       `env:"CALL_DIAL_TONE_ON_BEATS,2"`
		CallDialToneOffBeats float64       `env:"CALL_DIAL_TONE_OFF_BEATS,0"`
		CallBusyToneOnBeats  float64       `env:"CALL_BUSY_TONE_ON_BEATS,0.25"`
		CallBusyToneOffBeats float64       `env:"CALL_BUSY_TONE_OFF_BEATS,0.25"`
		CallBusyToneDuration time.Duration `env:"CALL_BUSY_TONE_DURATION,4s"` // how long the busy tone plays before the call ends

		// IVR: a call from Asterisk to CALL_IVR_EXTENSION plays dial tone, collects
		// digits up to the terminator and dials them on the line when they are in range.
		CallIVRExtension  string        `env:"CALL_IVR_EXTENSION,"` // empty disables the IVR
		CallIVRMinNumber  int           `env:"CALL_IVR_MIN_NUMBER,0"`
		CallIVRMaxNumber  int           `env:"CALL_IVR_MAX_NUMBER,300"`
		CallIVRMaxDigits  int           `env:"CALL_IVR_MAX_DIGITS,11"`
		CallIVRTerminator string        `env:"CALL_IVR_TERMINATOR,#"` // # or *
		CallIVRTimeout    time.Duration `env:"CALL_IVR_TIMEOUT,10s"`  // maximum wait for each key

		// Line dial: a caller on the line hears dial tone and dials an extension of
		// Asterisk. It needs full duplex, as the tone and the keys share the stream.
		CallLineDial        bool          `env:"CALL_LINE_DIAL_ENABLED,false"`
		CallLineDialPrefix  string        `env:"CALL_LINE_DIAL_PREFIX,1"` // digits the extension starts with
		CallLineDialDigits  int           `env:"CALL_LINE_DIAL_DIGITS,4"`
		CallLineDialTimeout time.Duration `env:"CALL_LINE_DIAL_TIMEOUT,10s"` // maximum wait for each key

		CallAnswerAfterRings int           `env:"CALL_ANSWER_AFTER_RINGS,0"` // rings before Asterisk is called; 0 or 1 calls at once
		CallMaxDuration      time.Duration `env:"CALL_MAX_DURATION,180s"`    // 0 means no limit
		CallUnderrunRepeats  int           `env:"CALL_UNDERRUN_REPEATS,2"`   // times the last audio block is sent again on underrun; 0 disables

		// Asterisk account. Server and username are required when SIP is enabled.
		SIPEnabled            bool          `env:"SIP_ENABLED,true"` // false: no Asterisk, the line is not bridged
		SIPServer             string        `env:"SIP_SERVER,"`
		SIPTransport          string        `env:"SIP_TRANSPORT,udp"` // udp, tcp or tls
		SIPUsername           string        `env:"SIP_USERNAME,"`
		SIPPassword           string        `env:"SIP_PASSWORD,"`
		SIPUserAgent          string        `env:"SIP_USER_AGENT,"` // empty: the username
		SIPLocalIP            string        `env:"SIP_LOCAL_IP,"`   // empty: detected
		SIPLocalPort          int           `env:"SIP_LOCAL_PORT,0"`
		SIPRTPPortMin         int           `env:"SIP_RTP_PORT_MIN,0"`
		SIPRTPPortMax         int           `env:"SIP_RTP_PORT_MAX,0"`
		SIPRegister           bool          `env:"SIP_REGISTER,true"`
		SIPRegisterExpiry     time.Duration `env:"SIP_REGISTER_EXPIRY,5m"`
		SIPRegisterRetry      time.Duration `env:"SIP_REGISTER_RETRY,15s"`
		SIPStartTimeout       time.Duration `env:"SIP_START_TIMEOUT,30s"`
		SIPRequestTimeout     time.Duration `env:"SIP_REQUEST_TIMEOUT,10s"`
		SIPRingTimeout        time.Duration `env:"SIP_RING_TIMEOUT,90s"`
		SIPIncomingBufferSize int           `env:"SIP_INCOMING_BUFFER_SIZE,4"`
		SIPCodecs             string        `env:"SIP_CODECS,pcma,pcmu"` // in order of preference
		SIPJitterBuffer       time.Duration `env:"SIP_JITTER_BUFFER,100ms"`
		SIPSendAhead          time.Duration `env:"SIP_SEND_AHEAD,60ms"`
		SIPDTMFDuration       time.Duration `env:"SIP_DTMF_DURATION,120ms"`
		SIPDTMFVolume         int           `env:"SIP_DTMF_VOLUME,10"` // -dBm0
		SIPDTMFPayload        int           `env:"SIP_DTMF_PAYLOAD,101"`
		SIPDTMFBufferSize     int           `env:"SIP_DTMF_BUFFER_SIZE,32"`

		SIPTLSCA         string `env:"SIP_TLS_CA,"` // empty: system roots
		SIPTLSCert       string `env:"SIP_TLS_CERT,"`
		SIPTLSKey        string `env:"SIP_TLS_KEY,"`
		SIPTLSServerName string `env:"SIP_TLS_SERVER_NAME,"`
		SIPTLSInsecure   bool   `env:"SIP_TLS_INSECURE,false"`
		SIPSRTP          bool   `env:"SIP_SRTP,false"`
		SIPRTPSymmetric  bool   `env:"SIP_RTP_SYMMETRIC,false"` // accept audio from any source (NAT)

		// Audio filters.
		AudioFormat         string        `env:"AUDIO_FORMAT,pcmu8"` // modem format: pcmu8 (unsigned 8-bit), pcms8 (signed 8-bit) or pcm16
		AudioFrameDuration  time.Duration `env:"AUDIO_FRAME_DURATION,20ms"`
		AudioHighPassCutoff float64       `env:"AUDIO_HIGHPASS_CUTOFF,200"` // Hz

		EchoEnabled  bool          `env:"ECHO_ENABLED,true"`
		EchoDelay    time.Duration `env:"ECHO_DELAY,0s"`
		EchoTail     time.Duration `env:"ECHO_TAIL,64ms"`
		EchoStep     float64       `env:"ECHO_STEP,0.3"`
		EchoBacklog  time.Duration `env:"ECHO_BACKLOG,1s"`
		EchoAuto     bool          `env:"ECHO_AUTO_DELAY,true"` // estimate the delay during the call
		EchoMaxDelay time.Duration `env:"ECHO_MAX_DELAY,500ms"`
		EchoSuppress bool          `env:"ECHO_SUPPRESS,true"` // residual echo and comfort noise

		NoiseEnabled   bool          `env:"NOISE_ENABLED,true"`
		NoiseGainFloor float64       `env:"NOISE_GAIN_FLOOR,0.15"`
		NoiseBias      float64       `env:"NOISE_BIAS,3"`
		NoiseWindow    time.Duration `env:"NOISE_WINDOW,1500ms"`
		NoiseKeepTones bool          `env:"NOISE_KEEP_TONES,true"`

		GainEnabled bool    `env:"GAIN_ENABLED,true"`
		GainTarget  float64 `env:"GAIN_TARGET,4000"` // RMS
		GainGate    float64 `env:"GAIN_GATE,200"`    // RMS
		GainMin     float64 `env:"GAIN_MIN,0.25"`
		GainMax     float64 `env:"GAIN_MAX,4"`
		GainAttack  float64 `env:"GAIN_ATTACK,0.005"`
		GainRelease float64 `env:"GAIN_RELEASE,0.0002"`
		GainKnee    float64 `env:"GAIN_KNEE,24000"`
	}
)

var (
	config    *Data
	configErr error
)

// GetConfig returns the configuration loaded at package initialization. Check
// GetConfigError before relying on its values.
func GetConfig() *Data {
	return config
}

// GetConfigError returns the loading or validation error, or nil.
func GetConfigError() error {
	return configErr
}

// init loads the configuration once, keeping the error for GetConfigError.
func init() {
	configErr = loadConfigEnv()
}

// loadConfigEnv fills the configuration from the environment and an optional
// .env file, then validates it.
func loadConfigEnv() error {
	if config == nil {
		config = &Data{}
	}

	_ = godotenv.Load()

	if err := getStructsValuesByTag(config, "env", getConfigEnv); err != nil {
		return err
	}

	return config.Validate()
}

// getConfigEnv resolves a tag split into name and default. It fails when the
// result is empty, unless the declared default is empty too.
func getConfigEnv(field reflect.Value, values []string) (string, error) {
	if len(values) == 0 {
		return "", fmt.Errorf("no environment variable specified")
	}

	tagName := values[0]

	envValue, exists := os.LookupEnv(tagName)
	if !exists && len(values) > 1 {
		envValue = values[1] // Use default value if provided
	}

	optional := len(values) > 1 && values[1] == ""
	if envValue == "" && !optional {
		return "", fmt.Errorf("environment variable %s is not set and no default value provided", tagName)
	}

	return envValue, nil
}

// getStructsValuesByTag sets every field of the struct pointed to by data that
// has the tagNameField tag, using f to resolve its raw value.
func getStructsValuesByTag(data any, tagNameField string, f func(field reflect.Value, values []string) (string, error)) error {
	value := reflect.ValueOf(data).Elem()
	typeOfConfig := value.Type()

	for i := 0; i < value.NumField(); i++ {
		fieldValue := value.Field(i)
		fieldType := typeOfConfig.Field(i)
		tag := fieldType.Tag.Get(tagNameField)
		if tag == "" {
			continue
		}

		// Split only once: the default may contain commas.
		values := strings.SplitN(tag, ",", 2)

		val, err := f(fieldValue, values)
		if err != nil {
			return err
		}

		err = setFieldValue(fieldValue, val, values[0])
		if err != nil {
			return err
		}
	}
	return nil
}

// setFieldValue converts envValue to the type of the field and stores it. The
// field is zeroed first, and envName only identifies it in errors.
func setFieldValue(fieldValue reflect.Value, envValue string, envName string) error {
	fieldType := fieldValue.Type()
	fieldValue.Set(reflect.Zero(fieldType))

	switch fieldValue.Kind() {
	case reflect.String:
		fieldValue.SetString(envValue)
	case reflect.Int:
		parsed, err := strconv.Atoi(envValue)
		if err != nil {
			return fmt.Errorf("invalid value for %s: %q", envName, envValue)
		}
		fieldValue.SetInt(int64(parsed))
	case reflect.Int64:
		if fieldType != reflect.TypeFor[time.Duration]() {
			return fmt.Errorf("unsupported config field type: %s", fieldType)
		}
		parsed, err := time.ParseDuration(envValue)
		if err != nil {
			return fmt.Errorf("invalid value for %s: %q", envName, envValue)
		}
		fieldValue.SetInt(int64(parsed))
	case reflect.Bool:
		parsed, err := strconv.ParseBool(envValue)
		if err != nil {
			return fmt.Errorf("invalid value for %s: %q", envName, envValue)
		}
		fieldValue.SetBool(parsed)
	case reflect.Float64:
		parsed, err := strconv.ParseFloat(envValue, 64)
		if err != nil {
			return fmt.Errorf("invalid value for %s: %q", envName, envValue)
		}
		fieldValue.SetFloat(parsed)
	case reflect.Uint:
		parsed, err := strconv.ParseUint(envValue, 10, 64)
		if err != nil {
			return fmt.Errorf("invalid value for %s: %q", envName, envValue)
		}
		fieldValue.SetUint(parsed)
	default:
		return fmt.Errorf("unsupported config field type: %s", fieldValue.Type())
	}
	return nil
}
