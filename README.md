# modem2sip

A gateway between a phone line and an Asterisk server, using a voice modem (Conexant CX93010) on a serial port. The program acts as a SIP extension:

- **Line → Asterisk:** when the line rings, it calls `CALL_EXTENSION`, passing on the number and name of the caller, and answers the line when Asterisk answers.
- **Asterisk → line:** when Asterisk calls the extension, it dials the number on the line.
- **HTTP API:** sends AT commands to the modem and returns the raw response.

> **Status:** tested only with a simulated modem and a simulated Asterisk. It has not yet run with a real CX93010 or a real Asterisk. The pending validations are listed in `todo.md`.

## Requirements

- Go 1.27.2 or later.
- A voice modem compatible with the Conexant CX930xx commands.
- Asterisk with PJSIP.

## Installation

```bash
go build -o modem2sip .
cp model.env .env      # adjust MODEM_PORTNAME, SIP_SERVER, SIP_USERNAME and SIP_PASSWORD
./modem2sip
```

On the Asterisk side, use the files in [asterisk/](asterisk/) as a base.

## Configuration

All configuration comes from environment variables or from the `.env` file; variables set in the environment take precedence over the file. [model.env](model.env) lists every variable with its default and a short explanation. Values outside the accepted range prevent startup, and each error is reported on its own line.

### Value formats

| Type | Format | Examples |
|---|---|---|
| `string` | Text. An empty value is allowed only where the variable is optional. | `COM3`, `/dev/ttyACM0`, `pcma,pcmu` |
| `int` | Whole number, decimal, may be negative. | `115200`, `-1`, `8100` |
| `float64` | Decimal number. Uses a dot (`.`) as the decimal separator. | `0.3`, `4000`, `0.0002` |
| `bool` | Boolean. Accepts `true`/`false`, `1`/`0`, `t`/`f`, `T`/`F`, `TRUE`/`FALSE`, `True`/`False`. | `true`, `0` |
| `duration` | Number followed by a unit: `ns`, `us`, `µs`, `ms`, `s`, `m`, `h`. Compound forms such as `1m30s` are accepted. A bare number without a unit is invalid, except `0`. | `200ms`, `5s`, `5m`, `1h30m`, `0s` |
| list | `string` with values separated by commas (`,`) or pipes (`\|`), as stated in each variable. | `pcma,pcmu` |

Enumerated `string` variables (for example `LOG_LEVEL`) are case-insensitive.

### Required variables

| Variable | Type | Default | Accepted values | Description |
|---|---|---|---|---|
| `MODEM_PORTNAME` | `string` | none (required) | Serial port name: `COM3` on Windows, `/dev/ttyACM0` on Linux. | Serial port where the modem is connected. Must not be empty. |
| `SIP_SERVER` | `string` | none (required with `SIP_ENABLED=true`) | `host` or `host:port`, such as `asterisk.local` or `192.168.0.10:5060`. | Address of the Asterisk server. If the port is omitted, the default SIP port is used. |
| `SIP_USERNAME` | `string` | none (required with `SIP_ENABLED=true`) | Extension name, such as `1001`. | Extension (SIP account) that the program registers as on Asterisk. |

### Logs

| Variable | Type | Default | Accepted values | Description |
|---|---|---|---|---|
| `LOG_LEVEL` | `string` | `info` | `debug`, `info`, `warn`, `error` | Minimum log level. `debug` also enables the SIP message trace, the byte-level modem traffic and RTP statistics. |
| `LOG_FORMAT` | `string` | `console` | `console` (readable text), `json` (one JSON object per line) | Log output format. Logs are written to standard error. |

### HTTP API

| Variable | Type | Default | Accepted values | Description |
|---|---|---|---|---|
| `HTTP_ENABLED` | `bool` | `true` | `true`, `false` | Enables the HTTP API for raw AT commands (`POST /at`). With `false`, the API is not started. |
| `HTTP_HOST` | `string` | `127.0.0.1` | IP address or host name. `127.0.0.1` accepts only local connections; `0.0.0.0` accepts connections from the network. | Address the API listens on. A warning is logged if the API is reachable from the network without `HTTP_TOKEN`. |
| `HTTP_PORT` | `int` | `8100` | `1` to `65535` | TCP port the API listens on. |
| `HTTP_TOKEN` | `string` | empty (no authentication) | Any text | If set, each request must send `Authorization: Bearer <token>`. Hidden in logs. |

### Serial port

| Variable | Type | Default | Accepted values | Description |
|---|---|---|---|---|
| `MODEM_BAUDRATE` | `int` | `115200` | `300` to `4000000` | Serial port speed, in bits per second. Must match the modem. |
| `MODEM_DATABITS` | `int` | `8` | `5` to `8` | Number of data bits per serial frame. |
| `MODEM_PARITY` | `int` | `0` | `0` none, `1` odd, `2` even, `3` mark, `4` space | Serial parity bit. |
| `MODEM_STOPBITS` | `int` | `0` | `0` one stop bit, `1` one and a half, `2` two stop bits | Number of stop bits. |
| `MODEM_EVENTS_BUFFER_SIZE` | `int` | `4096` | `1` to `1048576` (number of events) | Size of the queue of events received from the modem. |
| `MODEM_READ_BUFFER_SIZE` | `int` | `256` | `16` to `65536` (bytes) | Size of each read from the serial port. |
| `MODEM_READ_TIMEOUT` | `duration` | `200ms` | `10ms` to `10s` | How long a read from the serial port waits before returning what it has. |
| `MODEM_COMMAND_TIMEOUT` | `duration` | `5s` | `100ms` to `5m` | Maximum time to wait for a response to an AT command. When it expires, the API returns `504`. |
| `MODEM_CALL_TIMEOUT` | `duration` | `60s` | `1s` to `10m` | Maximum time to wait for the response to `ATD` (dial) and `ATA` (answer). |

### Modem setup

Commands sent to the modem when it starts, in this order: `ATZ` (reset, if `MODEM_RESET=true`), `ATE0` (echo off), line setup commands (for `fxo`: `AT+GCI`, `AT+FCLASS=8`, `AT+VCID`, `AT+VSD`, `AT+VTD`, `AT+VGR`, `AT+VGT` and `AT+VSM`, each one when enabled in the table below), `ATS0` (auto-answer), and then `MODEM_INIT_COMMANDS`.

On `fxo`, the voice settings (`AT+VSD`, `AT+VTD`, `AT+VGR`, `AT+VGT` and `AT+VSM`) are sent again before each call takes the line. If the modem refuses one at that moment, the error is logged and the call goes on.

| Variable | Type | Default | Accepted values | Description |
|---|---|---|---|---|
| `MODEM_LINE_TYPE` | `string` | `fxo` | `fxo` (analog landline), `gsm` (GSM module with SIM card) | Type of line. `fxo` sends `AT+FCLASS=8` (voice mode). `gsm` only prepares the modem; calls have no audio and are not connected. |
| `MODEM_RESET` | `bool` | `true` | `true`, `false` | Sends `ATZ` before setup. Note: `ATZ` also turns the echo back on, which is why echo is turned off after the reset. |
| `MODEM_CALLER_ID` | `bool` | `true` | `true`, `false` | Enables caller ID reporting: `AT+VCID=1` on `fxo`, `AT+CLIP=1` on `gsm`. |
| `MODEM_AUTO_ANSWER_RINGS` | `int` | `0` | `-1` to `255` (rings) | Number of rings before the modem answers on its own (`ATS0`). `0` sends `ATS0=0` (automatic answer off, the normal mode for this program). `-1` does not send the command and keeps the modem's own setting. |
| `MODEM_VOICE_CODEC` | `int` | `1` | `-1` to `255` | Codec for the voice mode (`AT+VSM=codec,rate,0,0`, without silence compression). On the CX93010, `1` is 8-bit unsigned PCM. `-1` does not send the command and keeps the modem's current codec. |
| `MODEM_VOICE_SAMPLE_RATE` | `int` | `8000` | `8000` only | Sample rate of the voice mode, in Hz. The program supports only 8000 Hz. |
| `MODEM_PIN` | `string` | empty | 4 digits, usually | SIM PIN. Used only when `MODEM_LINE_TYPE=gsm`, and only if the SIM asks for it (a wrong PIN can block the card). Hidden in logs. |
| `MODEM_INIT_COMMANDS` | `string` | empty | AT commands separated by `\|`, such as `AT+VRN=0\|AT+VRX=...` | Extra AT commands sent after setup, in order. Empty items are ignored. Hidden in logs, since they may contain sensitive data. |
| `MODEM_RECONNECT_DELAY` | `duration` | `5s` | `100ms` to `10m` | Time to wait before reopening the serial port after a failure. While the port is closed, the API returns `503`. |
| `MODEM_COUNTRY_CODE` | `string` | `AE` | two hex digits, or empty | Country sent with `AT+GCI`, before voice mode. Empty does not send it. |
| `MODEM_SILENCE_ENABLED` | `bool` | `false` | `true`, `false` | Declares the intent to use `AT+VSD`. `false` never sends it, whatever the other `MODEM_SILENCE_*` values. |
| `MODEM_SILENCE_MODE` | `int` | `128` | `-1` to `255` | Sensitivity (`sds`) of `AT+VSD=sds,sdi`: line noise treated as silence. `-1` does not send the command. |
| `MODEM_SILENCE_DETECTION` | `bool` | `false` | `true`, `false` | `false` sends `sdi=0`, turning the modem's long-term silence detection off. `true` sends `MODEM_SILENCE_INTERVAL`. Needed, together with `MODEM_SILENCE_ENABLED=true`, for `CALL_SILENCE_HANGUP` to work. |
| `MODEM_SILENCE_INTERVAL` | `int` | `50` | `0` to `255` | Silence interval (`sdi`) in tenths of a second (`50` = 5.0 s), used when `MODEM_SILENCE_DETECTION=true`. |
| `MODEM_VOICE_RX_GAIN` | `int` | `128` | `-1` to `255` | Gain of the audio from the line, `AT+VGR`. `-1` does not send the command. Check the scale in the modem manual. |
| `MODEM_VOICE_TX_GAIN` | `int` | `128` | `-1` to `255` | Gain of the audio to the line, `AT+VGT`. `-1` does not send the command. |
| `MODEM_VOICE_DTMF_DURATION` | `int` | `30` | `-1` to `255` | Duration of the DTMF tones the modem detects, `AT+VTD`. `-1` does not send the command. |

### Call control

| Variable | Type | Default | Accepted values | Description |
|---|---|---|---|---|
| `CALL_EXTENSION` | `string` | `s` | Any non-empty name, such as `1001` or `s`. | SIP extension on Asterisk that receives the calls coming from the line. It is the destination of the INVITE sent when the line rings. |
| `CALL_CALLERID_WAIT` | `duration` | `4s` | `0s` to `30s` | Time to wait for the caller ID after the ring, before dialing Asterisk. `0s` does not wait. |
| `CALL_RING_TIMEOUT` | `duration` | `7s` | `2s` to `1m` | If no `RING` arrives within this time, the caller is assumed to have hung up and the call is dropped. |
| `CALL_DIAL_DELAY` | `duration` | `0s` | `0s` to `30s` | After the number is dialed, wait this long before the voice settings and the line are taken. `0s` takes the line at once. |
| `CALL_DUPLEX` | `string` | `full` | `full` (listens and speaks at the same time, uses `AT+VTR`), `half` (takes turns, uses `AT+VRX` and `AT+VTX`) | Use `half` if the modem does not support full duplex. In half duplex, echo cancellation is disabled. |
| `CALL_HALF_THRESHOLD` | `float64` | `500` | `1` to `32767` (RMS) | Half duplex only. Volume level above which the program starts transmitting to the line instead of listening. |
| `CALL_HALF_HANG` | `duration` | `600ms` | `100ms` to `10s` | Half duplex only. Silence time after which the program switches back to listening. |
| `CALL_SILENCE_HANGUP` | `bool` | `false` | `true`, `false` | Hangs up when the modem reports prolonged silence (`<DLE>` silence codes). |
| `CALL_BUSY_HANGUP` | `bool` | `true` | `true`, `false` | Hangs up when the modem reports the line busy (`<DLE>b`). `false` ignores those reports; the call then ends only by the other side or by SIP. |
| `CALL_BUSY_CONFIRMS` | `int` | `2` | `1` to `10` | How many busy reports within `CALL_BUSY_WINDOW` end the call. `1` hangs up at the first one. Every report is logged, so a false one can be told apart. |
| `CALL_BUSY_WINDOW` | `duration` | `3s` | `500ms` to `1m` | Window in which the busy reports are counted. Older reports are forgotten. |
| `CALL_EARLY_MEDIA` | `bool` | `false` | `true`, `false` | Answers the line when Asterisk sends `183` (early media), before the call is answered. The call may start being billed earlier. |
| `CALL_TRANSFER_ENABLED` | `bool` | `false` | `true`, `false` | Accepts `REFER` (transfer). The transfer is done as a hook flash followed by the dialed number on the line. Useful behind a PABX. |
| `CALL_DTMF_LEVEL` | `float64` | `6000` | `100` to `16000` | Amplitude of each DTMF tone sent to the line (keys pressed on the Asterisk side). |
| `CALL_RECORD_ENABLE` | `bool` | `false` | `true`, `false` | Records each call to a WAV file named `AAAAMMDD-HHMMSS_origin_to_destination.wav`. |
| `CALL_RECORD_PATH` | `string` | `recordings` | any directory | Where the recordings are saved. The directory is created when needed. |
| `CALL_RECORD_STEREO` | `bool` | `true` | `true`, `false` | `true`: the line is the left channel and Asterisk the right. `false`: both are mixed into one channel. |
| `CALL_TONE_REFERENCE_HZ` | `float64` | `425` | `200` to `1000` | Frequency of A4 (MIDI note 69), the reference of the tones. The default, 425 Hz, is the Brazilian standard. |
| `CALL_TONE_BPM` | `float64` | `60` | `20` to `300` | Tempo of the tones in beats per minute. At 60 BPM a beat lasts one second. |
| `CALL_TONE_LEVEL` | `float64` | `8000` | `100` to `16000` | Peak amplitude of the tones. |
| `CALL_DIAL_TONE_ON_BEATS` | `float64` | `2` | `0.0625` to `16` | Dial tone: beats of sound in each cycle. |
| `CALL_DIAL_TONE_OFF_BEATS` | `float64` | `0` | `0` to `16` | Dial tone: beats of silence in each cycle. `0` makes the dial tone continuous. |
| `CALL_BUSY_TONE_ON_BEATS` | `float64` | `0.25` | `0.0625` to `16` | Busy tone: beats of sound in each cycle. At 60 BPM, `0.25` is 250 ms. |
| `CALL_BUSY_TONE_OFF_BEATS` | `float64` | `0.25` | `0` to `16` | Busy tone: beats of silence in each cycle. At 60 BPM, `0.25` is 250 ms. |
| `CALL_BUSY_TONE_DURATION` | `duration` | `4s` | `0s` to `1m` | How long the busy tone plays before the call ends. |
| `CALL_IVR_EXTENSION` | `string` | empty | any number | Asterisk number that starts the IVR: its calls play dial tone, collect digits up to the terminator and dial them on the line. Empty disables the IVR. |
| `CALL_IVR_MIN_NUMBER` | `int` | `0` | `0` to `2147483647` | Lowest number the IVR accepts. |
| `CALL_IVR_MAX_NUMBER` | `int` | `300` | up to `2147483647` | Highest number the IVR accepts. Numbers out of range hear the busy tone. |
| `CALL_IVR_MAX_DIGITS` | `int` | `11` | `1` to `20` | Most digits the IVR collects. |
| `CALL_IVR_TERMINATOR` | `string` | `#` | `#` or `*` | Key that ends the digits. It is not dialed. |
| `CALL_IVR_TIMEOUT` | `duration` | `10s` | `1s` to `2m` | Maximum wait for each key. |
| `CALL_LINE_DIAL_ENABLED` | `bool` | `false` | `true`, `false` | A caller on the line hears dial tone and dials an extension of Asterisk. Needs `CALL_DUPLEX=full`. |
| `CALL_LINE_DIAL_PREFIX` | `string` | `1` | digits only, or empty | Digits the extension starts with. |
| `CALL_LINE_DIAL_DIGITS` | `int` | `4` | prefix length + 1 to `20` | Number of digits the caller dials. |
| `CALL_LINE_DIAL_TIMEOUT` | `duration` | `10s` | `1s` to `2m` | Maximum wait for each key. |
| `CALL_ANSWER_AFTER_RINGS` | `int` | `0` | `0` to `20` | Rings before Asterisk is called, so other phones on the line can answer first. `0` or `1` calls at once. If the line stops ringing first, the call is dropped. |
| `CALL_MAX_DURATION` | `duration` | `180s` | `0s` (no limit) to `24h` | Ends a connected call after this time. |
| `CALL_UNDERRUN_REPEATS` | `int` | `2` | `0` to `10` | When the modem runs out of audio to send (`<DLE>u`), the last block is sent again this many times. `0` disables it. |

### SIP

| Variable | Type | Default | Accepted values | Description |
|---|---|---|---|---|
| `SIP_ENABLED` | `bool` | `true` | `true`, `false` | Connects the line to Asterisk. With `false`, SIP is not started, the other `SIP_*` variables are not needed, and a ring is only logged: the program does not touch the line, which can be controlled through the HTTP API. |
| `SIP_TRANSPORT` | `string` | `udp` | `udp`, `tcp`, `tls` (case-insensitive) | Transport protocol for SIP signaling. |
| `SIP_PASSWORD` | `string` | empty | Any text | Extension password, used for digest authentication. Hidden in logs. |
| `SIP_USER_AGENT` | `string` | empty (uses `SIP_USERNAME`) | Any text | Value of the `User-Agent` header in SIP messages. |
| `SIP_LOCAL_IP` | `string` | empty (detected) | IP address of this machine | Local address announced in SIP and RTP. When empty, the address of the route to the server is used. Set it if the machine has more than one network interface. |
| `SIP_LOCAL_PORT` | `int` | `0` | `0` to `65535` | Local SIP port. `0` picks a free port. |
| `SIP_RTP_PORT_MIN` | `int` | `0` | `0` to `65535` | Lowest port for audio (RTP). Use with `SIP_RTP_PORT_MAX` to open a range in a firewall. `0` with `SIP_RTP_PORT_MAX=0` picks any port. |
| `SIP_RTP_PORT_MAX` | `int` | `0` | `0` to `65535`, not lower than `SIP_RTP_PORT_MIN` | Highest port for audio (RTP). |
| `SIP_REGISTER` | `bool` | `true` | `true`, `false` | Registers the extension on the server. With `false`, the program only receives calls sent directly to it, without registration. |
| `SIP_REGISTER_EXPIRY` | `duration` | `5m` | `10s` to `24h` | Registration validity requested from Asterisk. The program renews it before it expires. |
| `SIP_REGISTER_RETRY` | `duration` | `15s` | `1s` to `1h` | Time to wait before trying to register again after a failure. |
| `SIP_START_TIMEOUT` | `duration` | `30s` | `1s` to `10m` | Maximum time to wait for the SIP client to start (including registration) before the program stops. |
| `SIP_REQUEST_TIMEOUT` | `duration` | `10s` | `1s` to `5m` | Time to wait for a response to a SIP request (INVITE, REGISTER, BYE and so on). |
| `SIP_RING_TIMEOUT` | `duration` | `90s` | `1s` to `10m` | Time to wait for the call to be answered by the line when Asterisk calls the extension. |
| `SIP_INCOMING_BUFFER_SIZE` | `int` | `4` | `1` to `1024` (number of messages) | Number of incoming SIP messages that can wait to be processed. |
| `SIP_CODECS` | list of `string` | `pcma,pcmu` | `pcma` (G.711 A-law), `pcmu` (G.711 μ-law), separated by commas | Audio codecs offered and accepted, in order of preference. Empty uses both. |
| `SIP_JITTER_BUFFER` | `duration` | `100ms` | `20ms` to `2s` | Buffer that absorbs variations in arrival time of RTP packets. Larger values add delay and reduce cuts. |
| `SIP_SEND_AHEAD` | `duration` | `60ms` | `0s` to `1s` | How much audio is sent ahead of the clock, to cover timing variations. |
| `SIP_DTMF_DURATION` | `duration` | `120ms` | `40ms` to `8s` | Duration of each DTMF tone sent to Asterisk (RFC 2833) or to the line. |
| `SIP_DTMF_VOLUME` | `int` | `10` | `1` to `63` (dBm0) | Volume of the DTMF tones, in negative dBm0 (`10` means -10 dBm0). |
| `SIP_DTMF_PAYLOAD` | `int` | `101` | `96` to `127` | RTP payload type used for DTMF events (RFC 2833). Must match the Asterisk configuration. |
| `SIP_DTMF_BUFFER_SIZE` | `int` | `32` | `1` to `1024` (number of events) | Size of the queue of DTMF keys waiting to be sent. |
| `SIP_TLS_CA` | `string` | empty (system roots) | Path to a PEM file | Certificate authority used to verify the server in TLS. Empty uses the operating system's certificates. |
| `SIP_TLS_CERT` | `string` | empty | Path to a PEM file | Client certificate for TLS. Must be set together with `SIP_TLS_KEY`. Optional. |
| `SIP_TLS_KEY` | `string` | empty | Path to a PEM file | Private key of `SIP_TLS_CERT`. Must be set together with `SIP_TLS_CERT`. |
| `SIP_TLS_SERVER_NAME` | `string` | empty | Host name | Name expected in the server's certificate. Useful when `SIP_SERVER` is an IP address. |
| `SIP_TLS_INSECURE` | `bool` | `false` | `true`, `false` | Does not verify the server's certificate. For tests only. |
| `SIP_SRTP` | `bool` | `false` | `true`, `false` | Encrypts audio (SRTP, with SDES key exchange). Use together with `SIP_TRANSPORT=tls`, since the keys travel in the SIP message. |
| `SIP_RTP_SYMMETRIC` | `bool` | `false` | `true`, `false` | Accepts audio from any source address and replies to it. Use when Asterisk is behind NAT. |

### Audio

| Variable | Type | Default | Accepted values | Description |
|---|---|---|---|---|
| `AUDIO_FORMAT` | `string` | `pcmu8` | `pcmu8` (8-bit unsigned PCM, silence at 128), `pcms8` (8-bit signed PCM, silence at 0), `pcm16` (16-bit signed PCM) | Format of the audio exchanged with the modem, in both directions. The bridge converts it to 16 bits before processing. Use `pcms8` if the line audio sits at 0 and 255 instead of around 128. |
| `AUDIO_FRAME_DURATION` | `duration` | `20ms` | `5ms` to `200ms` | Duration of each audio frame processed by the filters. |
| `AUDIO_HIGHPASS_CUTOFF` | `float64` | `200` | `1` to `3999` (Hz) | Cutoff frequency of the high-pass filter, which removes low-frequency hum and noise. |

### Echo cancellation

| Variable | Type | Default | Accepted values | Description |
|---|---|---|---|---|
| `ECHO_ENABLED` | `bool` | `true` | `true`, `false` | Enables the echo canceller. Disabled automatically in half duplex. |
| `ECHO_DELAY` | `duration` | `0s` | `0s` to `2s` | Starting estimate of the time between sending audio to the line and hearing its echo, spent in the serial and modem buffers. Underestimating is safer. |
| `ECHO_TAIL` | `duration` | `64ms` | `1ms` to `500ms` | Length of the echo path the canceller models, counted from the delay. |
| `ECHO_STEP` | `float64` | `0.3` | `0.001` to `1.999` (exclusive of `2`) | Adaptation speed of the canceller. Higher values adapt faster but are less stable. |
| `ECHO_BACKLOG` | `duration` | `1s` | `20ms` to `10s` | How much reference audio is kept while nothing is received from the line. |
| `ECHO_AUTO_DELAY` | `bool` | `true` | `true`, `false` | Measures the echo delay during the call, up to `ECHO_MAX_DELAY`. `ECHO_DELAY` becomes the starting point. |
| `ECHO_MAX_DELAY` | `duration` | `500ms` | `0s` to `2s` | Largest delay the automatic measurement can find. |
| `ECHO_SUPPRESS` | `bool` | `true` | `true`, `false` | Mutes the echo that remains when only the far side is heard, and fills the silence with comfort noise similar to the line's. |

### Noise reduction

| Variable | Type | Default | Accepted values | Description |
|---|---|---|---|---|
| `NOISE_ENABLED` | `bool` | `true` | `true`, `false` | Enables noise reduction. |
| `NOISE_GAIN_FLOOR` | `float64` | `0.15` | `0.001` to `1` | Largest attenuation applied to a frequency, as a factor (`0.15` is about -16 dB). Lower values remove more noise but may sound artificial. |
| `NOISE_BIAS` | `float64` | `3` | `0.1` to `100` | Correction for the noise floor estimate, which tends to underestimate the average noise. |
| `NOISE_WINDOW` | `duration` | `1500ms` | `100ms` to `30s` | How far back the quietest level is searched. It must be long enough to include a pause in speech. |
| `NOISE_KEEP_TONES` | `bool` | `true` | `true`, `false` | Does not attenuate tones (ringing, busy signal, music on hold), so they are not mistaken for noise. |

### Automatic gain control

| Variable | Type | Default | Accepted values | Description |
|---|---|---|---|---|
| `GAIN_ENABLED` | `bool` | `true` | `true`, `false` | Enables automatic gain control. |
| `GAIN_TARGET` | `float64` | `4000` | `1` to `32767` (RMS) | Target level for the audio, in RMS. `4000` is about -18 dBFS. |
| `GAIN_GATE` | `float64` | `200` | `1` to `32767` (RMS) | Level below which the audio is considered silence and the gain is not raised. `200` is about -44 dBFS. |
| `GAIN_MIN` | `float64` | `0.25` | `0.01` to `100` | Lowest gain that can be applied. |
| `GAIN_MAX` | `float64` | `4` | `GAIN_MIN` to `100` | Highest gain that can be applied. |
| `GAIN_ATTACK` | `float64` | `0.005` | `0.000001` to `1` | Speed of gain reduction when the audio is loud. Higher values react faster. |
| `GAIN_RELEASE` | `float64` | `0.0002` | `0.000001` to `1` | Speed of gain increase when the audio is quiet. Lower values are smoother. |
| `GAIN_KNEE` | `float64` | `24000` | `1` to `32766` | Level above which peaks are compressed, to avoid distortion. |

## HTTP API for AT commands

`POST /at`, with one command in the body. The response is what the modem sent, including the echo and line breaks.

```bash
curl -X POST http://127.0.0.1:8100/at --data 'ATI'
curl -X POST http://127.0.0.1:8100/at -H "Authorization: Bearer $HTTP_TOKEN" --data 'AT+VSM=?'
```

In PowerShell, use `curl.exe` instead of `curl`.

| Status | Meaning |
|---|---|
| 200 | Response from the modem (including `ERROR`). |
| 400 | Empty body, more than one command, or a voice data command (`+VRX`, `+VTX`, `+VTR`). |
| 401 | Token missing or wrong. |
| 403 | Request coming from a browser (`Origin` header). |
| 409 | A call is using the modem and the request was canceled or expired while waiting. |
| 503 | Modem disconnected. |
| 504 | The modem did not respond in time; the body contains what arrived. |

**During a call** (from the first ring or the SIP call until the line is released), the request blocks: the command is sent only after the call ends. If the client gives up first (for example `curl --max-time 10`), nothing is sent. With `CALL_MAX_DURATION=0s` the wait has no limit.

**Warning:** anyone who can reach the API can place calls through your line. For that reason it listens only on `127.0.0.1`. To open it to the network, set `HTTP_HOST=0.0.0.0` and an `HTTP_TOKEN`; there is no HTTPS, so use a local network or a VPN.

Commands such as `ATZ`, `AT&F` or `AT+FCLASS=0` undo the modem setup. On `fxo`, voice mode (`AT+FCLASS=8`) is set again before the next call, but the other settings (caller ID, codec, gains and so on) are not: restart the program after these commands.

## Logs

Logs use [zap](https://github.com/uber-go/zap) and are written to standard error, as text or JSON (`LOG_FORMAT`). At the `info` level, every modem event is logged (`RING` also has its own message), as are voice events (`<DLE>` codes), keys pressed, SIP calls and how long each dial on the phone line took (`line dial returned`). With `LOG_LEVEL=debug`, the following also appear:

- each byte sent and received from the modem in command mode, each interpreted line and the time of each response;
- `<DLE>` codes and statistics of the voice stream, including the minimum, maximum and mean level of the audio from the line (`rx_min`, `rx_max`, `rx_mean`);
- `audio level` lines every 5 seconds, with the RMS and peak of each direction before and after its filters (`line_raw`, `line_filtered`, `remote_raw`, `remote_filtered`);
- complete SIP messages and RTP statistics;
- `RING line received` (info) for every ring the modem reports, with whether a command is waiting and whether voice mode is on; `event loop started`, `event loop alive` (debug, every 30 s) and `event loop stopped`, so that a silent line can be told from a loop that stopped;
- `voice mode entered` and `modem back to command mode` (info), the changes of state that decide whether the modem's text is read;
- `line text arrived during voice mode and was not read as an event` (warn) when `RING`, `NO CARRIER` or `BUSY` arrives while the modem is in voice mode, where text is read as audio.
- echo delay estimates, HTTP requests and the loaded configuration.

Audio is not logged byte by byte. The SIP password, API token, authentication response and SRTP keys are hidden. The modem logs show the data of every command as it is, including `ATD`, `ATA`, `AT+CPIN` and `AT+CMGS` (the dialed number, the PIN and the responses to them), so use `LOG_LEVEL=debug` only where those values may be seen. Phone numbers and caller names also appear in the `bridge` and SIP logs, such as the destination of each call.

## Disabling SIP or HTTP

| `SIP_ENABLED` | `HTTP_ENABLED` | What runs |
|---|---|---|
| `true` | `true` | Gateway and API (default). |
| `true` | `false` | Gateway only. |
| `false` | `true` | Modem setup and API, without Asterisk. |
| `false` | `false` | Modem setup only; its events are logged. |

## How it works

```
line ── modem ──serial── [modem] ── [filter] ── [sip] ──SIP/RTP── Asterisk
                             │           │         │
                             └────── [bridge] ─────┘
                                        │
                             [api] POST /at
```

`main` only wires the packages together: it reads the configuration, creates each object and starts the modem, the SIP client and the API.

| Package | What it is | Responsibilities |
|---|---|---|
| `main` | Entry point (`main.go`). | Builds the logger, the modem, the SIP client, the filters, the bridge and the API from the configuration. Reconnects the modem when the serial port is lost. |
| `config` | Configuration. | Declares every parameter, reads it from the environment and from `.env`, and checks each value against its accepted range before startup. |
| `modem` | Connection to the modem. | Opens the serial port and sends AT commands one at a time, matching each response to its command. Publishes unsolicited lines, such as `RING`, as events. Starts and leaves voice mode and decodes the `<DLE>` codes. |
| `at` | AT command set. | Defines the commands the program sends to the modem: generic (reset, dial, answer, hang up), fixed line (voice mode and its settings) and GSM (PIN, signal, registration, operator). They go through the `modem` package. |
| `sip` | SIP endpoint. | Registers the extension on Asterisk and renews it. Places and receives calls. Carries the G.711 audio over RTP (or SRTP) and sends and receives DTMF (RFC 2833 or SIP INFO). |
| `filter` | Audio processing. | Cleans the audio of each call in both directions: high-pass filter, echo cancellation, noise reduction and automatic gain control. Also estimates the echo delay and detects speech. |
| `tone` | Progress tones. | Synthesizes the dial and busy tones from notes (MIDI number, tempo in beats), so the frequency and cadence come from the configuration. |
| `bridge` | Call control. | Joins the line to Asterisk. Decides what to do with each ring or call, plays the tones, collects the digits of the IVR and of line dial, converts the audio between the modem and SIP, switches between listening and speaking in half duplex, handles transfers and records the calls. |
| `api` | HTTP. | Serves `POST /at`: sends the command to the modem and returns the response. Checks the bearer token and rejects requests from browsers. |

Only one call at a time: a second call from Asterisk receives `486`. If the serial port fails, the program tries to reopen it and responds `503` in the meantime.

### Audio

The modem works with 8-bit unsigned PCM at 8 kHz (`AT+VSM=1,8000,0,0`), which the program converts to 16 bits. By default it uses `AT+VTR` (both directions at once). The CX930xx's `AT+VTR` does not cancel echo; the program does that. With `CALL_DUPLEX=half`, it switches between listening and speaking according to the volume coming from Asterisk, without allowing interruption.

Keys pressed on the line arrive as `<DLE>` codes and are sent over RTP (or SIP INFO). Keys pressed on Asterisk are generated as tones inside the audio, so as not to interrupt the voice stream.

### Call flows

- **Line → Asterisk:** when the line rings, the program waits for `CALL_ANSWER_AFTER_RINGS` rings, if set, so that other phones on the line can answer first. Then it calls `CALL_EXTENSION`. With `CALL_LINE_DIAL_ENABLED=true`, it answers the line instead, plays dial tone and collects `CALL_LINE_DIAL_DIGITS` digits that start with `CALL_LINE_DIAL_PREFIX`; that extension is then called. An invalid extension gets the busy tone.
- **Asterisk → line:** a call to `CALL_IVR_EXTENSION` is answered by the program, which plays dial tone, collects digits up to `CALL_IVR_TERMINATOR` and dials them on the line when they are in range. Any other call is dialed on the line directly. Either way, the number is dialed in command mode (`ATD<number>;`, as in the pstnxsip project), then the program waits `CALL_DIAL_DELAY` and takes the line in voice mode. If the line is busy, or the number is out of range, the caller hears the busy tone for `CALL_BUSY_TONE_DURATION`.
- **Tones:** dial and busy tones are synthesized from notes: A4 at `CALL_TONE_REFERENCE_HZ`, tempo `CALL_TONE_BPM`, durations in beats. With the defaults, the tones follow the Brazilian standard: dial tone is continuous at 425 Hz, and busy tone is 250 ms on and 250 ms off at 425 Hz. Ringback and reorder tones are not generated.
- **Maximum duration:** a connected call ends after `CALL_MAX_DURATION`.
- **Recording:** with `CALL_RECORD_ENABLE=true`, each call is written to `CALL_RECORD_PATH` as `AAAAMMDD-HHMMSS_origin_to_destination.wav`, 8 kHz 16-bit PCM. For a call from the line, the origin is the caller number; for a call from Asterisk, it is the caller ID. The destination is the extension or the number dialed. Tones and IVR digits are not recorded.
- **Underrun:** when the modem reports `<DLE>u` (no audio to send), the last audio block is sent again `CALL_UNDERRUN_REPEATS` times.

## Limitations

- The analog line does not signal when the other side answers: the call is considered answered right after dialing. If `ATD` takes a long time to return, adjust the modem's ring timing (`MODEM_INIT_COMMANDS=AT+VRN=0`).
- Hanging up from the line depends on what the modem detects (busy or dial tone, current interruption and, optionally, silence).
- On GSM (`MODEM_LINE_TYPE=gsm`) there is only modem setup and AT commands; calls have no audio and are not connected.
- Only G.711. There are no wideband codecs.
- Line dial needs full duplex (`CALL_DUPLEX=full`). While Asterisk rings the extension, the caller on the line hears silence, since there is no ringback tone yet.
- `CALL_ANSWER_AFTER_RINGS` cannot tell when another phone answers. It notices only when the rings stop, within `CALL_RING_TIMEOUT`.
- `CALL_SILENCE_HANGUP` works only with `MODEM_SILENCE_ENABLED=true` and `MODEM_SILENCE_DETECTION=true`.
- `CALL_BUSY_HANGUP` works on the busy report of the line during a call (`<DLE>b`), which can be a false alarm. With `CALL_BUSY_CONFIRMS=2`, a call ends only when two reports come within `CALL_BUSY_WINDOW`; a single report is logged as `busy report not confirmed yet`.

## Tests

```bash
go test ./...
```
