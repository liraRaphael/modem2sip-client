/*
File: media.go
Description: RTP/SRTP media of a call: PCM16 audio reading and writing with real-time pacing, G.711 framing
and DTMF events (RFC 4733).
Authors: liraRaphael and Claude (AI)
*/

package sip

import (
	"bytes"
	cryptorand "crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/pion/srtp/v3"
	"go.uber.org/zap"
)

const (
	frameSamples  = 160 // 20 ms at 8 kHz
	frameDuration = 20 * time.Millisecond

	dtmfDigits = "0123456789*#ABCD" // position is the RFC 4733 event code
)

var errNoDTMFEvents = errors.New("sip: the other side does not accept DTMF events")

// ErrCallEnded is returned when the call or its audio is already closed.
var ErrCallEnded = errors.New("sip: call ended")

// media is the RTP side of one call. Read and Write use 16-bit little endian
// mono PCM at 8 kHz, the format the filter package works with.
type media struct {
	conn  *net.UDPConn
	sdpID uint32

	codecs      []uint8 // accepted, in order of preference
	jitter      time.Duration
	sendAhead   time.Duration
	dtmfPackets int
	dtmfVolume  byte

	frames chan []int16
	dtmf   chan byte
	closed chan struct{}
	once   sync.Once

	mu      sync.RWMutex // guards remote and peers
	remote  session
	peers   []net.IP // addresses audio is accepted from
	trusted []net.IP

	readMu   sync.Mutex
	pending  []byte
	nextRead time.Time

	writeMu   sync.Mutex
	partial   []byte
	sequence  uint16
	timestamp uint32
	ssrc      uint32
	nextSend  time.Time
	txPackets int

	log       *zap.Logger
	symmetric bool
	key       []byte        // our SRTP key and salt, nil without SRTP
	encrypt   *srtp.Context // used with writeMu held
	decrypt   *srtp.Context // guarded by mu
}

// srtpContext creates an AES-128 CM HMAC-SHA1-80 context from a concatenated key and salt.
func srtpContext(key []byte) (*srtp.Context, error) {
	return srtp.CreateContext(key[:keyLength], key[keyLength:], srtp.ProtectionProfileAes128CmHmacSha1_80)
}

// crypto is what our SDP announces for SRTP, answering with the tag offered.
func (m *media) crypto(tag string) []sdpCrypto {
	if m.key == nil {
		return nil
	}
	if tag == "" {
		tag = "1"
	}
	return []sdpCrypto{{tag: tag, key: m.key}}
}

// accepts reports whether the other side's encryption matches ours.
func (m *media) accepts(s session) bool { return (s.key == nil) == (m.key == nil) }

// newMedia opens an RTP socket on config.LocalIP, inside the port range when
// there is one. Audio is also accepted from the trusted addresses.
func newMedia(config Config, trusted []net.IP) (*media, error) {
	config = config.withDefaults()
	codecs, err := config.payloads()
	if err != nil {
		return nil, err
	}
	conn, err := listenRTP(net.ParseIP(config.LocalIP), config.RTPPortMin, config.RTPPortMax)
	if err != nil {
		return nil, fmt.Errorf("sip: open RTP port: %w", err)
	}
	jitterFrames := max(1, int(config.JitterBuffer/frameDuration))
	m := &media{
		conn:        conn,
		sdpID:       rand.Uint32(),
		codecs:      codecs,
		jitter:      time.Duration(jitterFrames) * frameDuration,
		sendAhead:   config.SendAhead,
		dtmfPackets: max(1, int(config.DTMFDuration/frameDuration)),
		dtmfVolume:  byte(config.DTMFVolume),
		frames:      make(chan []int16, jitterFrames),
		dtmf:        make(chan byte, config.DTMFBuffer),
		closed:      make(chan struct{}),
		trusted:     trusted,
		sequence:    uint16(rand.Uint32()),
		timestamp:   rand.Uint32(),
		ssrc:        rand.Uint32(),
		symmetric:   config.SymmetricRTP,
		log:         zap.NewNop(),
	}
	if config.SRTP {
		m.key = make([]byte, keyLength+saltLength)
		if _, err := cryptorand.Read(m.key); err != nil {
			conn.Close()
			return nil, err
		}
		if m.encrypt, err = srtpContext(m.key); err != nil {
			conn.Close()
			return nil, fmt.Errorf("sip: SRTP: %w", err)
		}
	}
	go m.receive()
	return m, nil
}

// listenRTP opens a UDP socket on ip, using the first free even port of the range.
// A zero portMin lets the system choose the port.
func listenRTP(ip net.IP, portMin, portMax int) (*net.UDPConn, error) {
	// A loopback binding cannot send RTP to a remote interface on Windows.
	// Use the wildcard for loopback configuration and keep the announced
	// SDP address independent from the socket bind address.
	if ip == nil || ip.IsLoopback() {
		ip = net.IPv4zero
	}
	if portMin == 0 {
		return net.ListenUDP("udp", &net.UDPAddr{IP: ip})
	}
	err := errors.New("no even port in the range")
	// RTP uses even ports.
	for port := portMin + portMin%2; port <= portMax; port += 2 {
		var conn *net.UDPConn
		if conn, err = net.ListenUDP("udp", &net.UDPAddr{IP: ip, Port: port}); err == nil {
			return conn, nil
		}
	}
	return nil, err
}

// port returns the local RTP port.
func (m *media) port() int { return m.conn.LocalAddr().(*net.UDPAddr).Port }

// setRemote sets or changes where the audio goes and comes from.
func (m *media) setRemote(s session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s.key != nil && (m.decrypt == nil || !bytes.Equal(s.key, m.remote.key)) {
		decrypt, err := srtpContext(s.key)
		if err != nil {
			m.log.Warn("SRTP context setup failed", zap.Error(err),
				zap.String("entity", "rtp_media"))
		}
		m.decrypt = decrypt
	}
	m.log.Debug("RTP remote configured", zap.Stringer("address", s.address), zap.Uint8("codec", s.codec),
		zap.Uint8("dtmf_payload", s.dtmf), zap.Bool("srtp", s.key != nil),
		zap.Any("raw_session", s))
	m.remote = s
	m.peers = append([]net.IP{s.address.IP}, m.trusted...)
}

// session returns the remote session and the addresses audio is accepted from.
func (m *media) session() (session, []net.IP) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.remote, m.peers
}

// close stops the media and closes the socket. It is safe to call more than once.
func (m *media) close() {
	m.once.Do(func() {
		close(m.closed)
		m.conn.Close()
	})
}

// receive reads RTP packets until the media is closed, queuing audio frames and DTMF keys.
func (m *media) receive() {
	var (
		buf          = make([]byte, 1500)
		lastSequence uint16
		lastSSRC     uint32
		started      bool
		lastDTMF     uint32
		seenDTMF     bool
		received     int
		discarded    int
		lastReport   = time.Now()
	)
	for {
		n, from, err := m.conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-m.closed:
				return
			default:
				continue // e.g. ICMP port unreachable reported on Windows
			}
		}

		if time.Since(lastReport) >= 5*time.Second {
			lastReport = time.Now()
			m.log.Debug("RTP receive statistics", zap.Int("packets", received), zap.Int("discarded", discarded),
				zap.Int("queued_frames", len(m.frames)),
				zap.String("raw_stats", fmt.Sprintf("packets=%d discarded=%d queued_frames=%d", received, discarded, len(m.frames))))
		}
		remote, peers := m.session()
		known := containsIP(peers, from.IP)
		if !known && !m.symmetric {
			discarded++
			if discarded == 1 {
				m.log.Warn("RTP from an unexpected address discarded", zap.Stringer("from", from))
			}
			continue
		}
		data := buf[:n]
		m.mu.RLock()
		decrypt := m.decrypt
		m.mu.RUnlock()
		if m.key != nil {
			if decrypt == nil {
				continue
			}
			if data, err = decrypt.DecryptRTP(nil, data, nil); err != nil {
				discarded++
				m.log.Debug("SRTP packet refused", zap.Stringer("from", from), zap.Error(err))
				continue
			}
		}
		p, err := parseRTP(data)
		if err != nil {
			discarded++
			continue
		}
		if !known {
			m.latch(from)
		}
		if received++; received == 1 {
			m.log.Debug("first RTP packet",
				zap.Stringer("from", from),
				zap.Uint8("payload_type", p.payloadType),
				zap.ByteString("raw_packet", data))
		}

		switch {
		case remote.dtmf != noDTMF && p.payloadType == remote.dtmf:
			// All packets of one key press share the timestamp.
			if len(p.payload) < 4 || int(p.payload[0]) >= len(dtmfDigits) || seenDTMF && p.timestamp == lastDTMF {
				continue
			}
			lastDTMF, seenDTMF = p.timestamp, true
			m.deliverDTMF(dtmfDigits[p.payload[0]])
		case p.payloadType == payloadPCMA || p.payloadType == payloadPCMU:
			// Drop duplicates and late packets.
			if started && p.ssrc == lastSSRC && int16(p.sequence-lastSequence) <= 0 {
				continue
			}
			started, lastSSRC, lastSequence = true, p.ssrc, p.sequence
			m.enqueue(decodeG711(p.payloadType, p.payload))
		}
	}
}

// latch sends the audio back where it comes from (symmetric RTP).
func (m *media) latch(from *net.UDPAddr) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.log.Info("RTP symmetric address learned",
		zap.String("entity", "rtp_media"),
		zap.String("remote_ip", from.IP.String()),
		zap.Int("remote_port", from.Port))
	address := *from
	m.remote.address = &address
	m.peers = append([]net.IP{address.IP}, m.peers...)
}

// deliverDTMF queues a received key, dropping it when the buffer is full.
func (m *media) deliverDTMF(digit byte) {
	m.log.Debug("DTMF received",
		zap.String("entity", "rtp_media"),
		zap.Bool("digit_present", digit != 0),
		zap.Uint8("raw_dtmf", digit),
		zap.String("raw_digit", string(digit)))
	select {
	case m.dtmf <- digit:
	default:
		m.log.Warn("DTMF dropped: buffer full")
	}
}

// enqueue drops the oldest frame when the reader is behind, to bound latency.
func (m *media) enqueue(frame []int16) {
	for {
		select {
		case m.frames <- frame:
			return
		default:
		}
		select {
		case <-m.frames:
		default:
		}
	}
}

// Read delivers the remote audio in real time: one frame every 20 ms, silence
// when nothing arrived. It returns io.EOF after the call ends.
func (m *media) Read(p []byte) (int, error) {
	m.readMu.Lock()
	defer m.readMu.Unlock()

	select {
	case <-m.closed:
		return 0, io.EOF
	default:
	}

	if len(m.pending) == 0 {
		now := time.Now()
		if now.Sub(m.nextRead) > m.jitter {
			m.nextRead = now // first read, or the reader stalled
		}
		select {
		case <-time.After(m.nextRead.Sub(now)):
		case <-m.closed:
			return 0, io.EOF
		}
		m.nextRead = m.nextRead.Add(frameDuration)

		var frame []int16
		select {
		case frame = <-m.frames:
		default:
			frame = make([]int16, frameSamples)
		}
		m.pending = make([]byte, 2*len(frame))
		for i, s := range frame {
			binary.LittleEndian.PutUint16(m.pending[2*i:], uint16(s))
		}
	}

	n := copy(p, m.pending)
	m.pending = m.pending[n:]
	return n, nil
}

// Write sends audio to the other side, blocking when called faster than real
// time.
func (m *media) Write(p []byte) (int, error) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	select {
	case <-m.closed:
		return 0, ErrCallEnded
	default:
	}

	m.partial = append(m.partial, p...)
	const frameBytes = 2 * frameSamples
	for len(m.partial) >= frameBytes {
		pcm := make([]int16, frameSamples)
		for i := range pcm {
			pcm[i] = int16(binary.LittleEndian.Uint16(m.partial[2*i:]))
		}
		m.partial = m.partial[frameBytes:]

		marker, err := m.pace()
		if err != nil {
			return 0, err
		}
		remote, _ := m.session()
		if err := m.send(remote, marker, remote.codec, encodeG711(remote.codec, pcm)); err != nil {
			return 0, err
		}
		m.timestamp += frameSamples
	}
	return len(p), nil
}

// pace waits for the time of the next frame and keeps the timestamp in step
// with the clock. It reports whether a new talk spurt starts.
func (m *media) pace() (bool, error) {
	now := time.Now()
	marker := false
	if late := now.Sub(m.nextSend); late > m.jitter {
		if !m.nextSend.IsZero() {
			m.timestamp += uint32(late/frameDuration) * frameSamples
		}
		m.nextSend, marker = now, true
	}
	if wait := m.nextSend.Sub(now) - m.sendAhead; wait > 0 {
		select {
		case <-time.After(wait):
		case <-m.closed:
			return false, ErrCallEnded
		}
	}
	m.nextSend = m.nextSend.Add(frameDuration)
	return marker, nil
}

// send must be called with writeMu held.
func (m *media) send(remote session, marker bool, payloadType uint8, payload []byte) error {
	// 0.0.0.0 means the other side put the call on hold.
	if remote.address == nil || remote.address.IP.IsUnspecified() {
		return nil
	}
	packet := rtpPacket{
		marker:      marker,
		payloadType: payloadType,
		sequence:    m.sequence,
		timestamp:   m.timestamp,
		ssrc:        m.ssrc,
		payload:     payload,
	}
	m.sequence++
	data := packet.marshal()
	if m.encrypt != nil {
		var err error
		if data, err = m.encrypt.EncryptRTP(nil, data, nil); err != nil {
			return fmt.Errorf("sip: encrypt RTP: %w", err)
		}
	}
	if m.txPackets++; m.txPackets%250 == 1 {
		m.log.Debug("RTP send statistics",
			zap.Int("packets", m.txPackets),
			zap.Stringer("to", remote.address),
			zap.String("raw_destination", remote.address.String()))
	}
	if _, err := m.conn.WriteToUDP(data, remote.address); err != nil {
		select {
		case <-m.closed:
			return ErrCallEnded
		default:
			return fmt.Errorf("sip: send RTP: %w", err)
		}
	}
	return nil
}

// DTMF delivers the keys pressed by the other side.
func (m *media) DTMF() <-chan byte { return m.dtmf }

// SendDTMF sends one key press as RFC 4733 events. Write waits meanwhile.
func (m *media) SendDTMF(digit byte) error {
	event := strings.IndexByte(dtmfDigits, digit)
	if event < 0 {
		return fmt.Errorf("sip: invalid DTMF digit %q", digit)
	}

	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	remote, _ := m.session()
	if remote.dtmf == noDTMF {
		return errNoDTMFEvents
	}

	// The final packet is repeated twice, in case it is lost.
	for i := 1; i <= m.dtmfPackets+2; i++ {
		step := min(i, m.dtmfPackets)
		payload := []byte{byte(event), m.dtmfVolume, 0, 0}
		if step == m.dtmfPackets {
			payload[1] |= 0x80 // end of event
		}
		binary.BigEndian.PutUint16(payload[2:], uint16(step*frameSamples))

		if err := m.send(remote, i == 1, remote.dtmf, payload); err != nil {
			return err
		}
		if i < m.dtmfPackets {
			select {
			case <-time.After(frameDuration):
			case <-m.closed:
				return ErrCallEnded
			}
		}
	}
	m.timestamp += uint32(m.dtmfPackets) * frameSamples
	return nil
}

// containsIP reports whether ip is in list.
func containsIP(list []net.IP, ip net.IP) bool {
	for _, candidate := range list {
		if candidate.Equal(ip) {
			return true
		}
	}
	return false
}
