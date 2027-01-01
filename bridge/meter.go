/*
File: meter.go
Description: Debug meters of the audio levels, placed before and after the filters of each direction, to tell whether a filter removes the speech.
Authors: liraRaphael and Claude (AI)
*/

package bridge

import (
	"io"
	"math"
	"time"

	"go.uber.org/zap"
)

// meterEvery is how often a levelMeter logs its levels.
const meterEvery = 5 * time.Second

// levelMeter passes PCM16 audio through unchanged and measures it. Every
// meterEvery it logs the RMS and the peak level at debug level. Meters placed
// before and after a filter show whether the filter attenuates the speech.
type levelMeter struct {
	src   io.Reader
	name  string
	log   *zap.Logger
	sumSq float64
	count int
	peak  int
	last  time.Time
}

// newLevelMeter measures the audio read from src, logging it under name.
func newLevelMeter(src io.Reader, name string, log *zap.Logger) *levelMeter {
	return &levelMeter{src: src, name: name, log: log, last: time.Now()}
}

// Read implements io.Reader. It returns what src returns and measures the
// samples read, logging the levels once meterEvery has passed.
func (m *levelMeter) Read(p []byte) (int, error) {
	n, err := m.src.Read(p)
	for _, s := range toSamples(p[:n]) {
		m.add(s)
	}
	if time.Since(m.last) >= meterEvery {
		m.report()
	}
	return n, err
}

// add records one sample in the levels of the current period.
func (m *levelMeter) add(s int16) {
	v := int(s)
	m.sumSq += float64(v) * float64(v)
	m.count++
	if v < 0 {
		v = -v
	}
	m.peak = max(m.peak, v)
}

// report logs the levels of the current period and starts a new one. A period
// without samples is not logged.
func (m *levelMeter) report() {
	if m.count > 0 {
		m.log.Debug("audio level",
			zap.String("entity", "audio"),
			zap.String("path", m.name),
			zap.Float64("rms", math.Sqrt(m.sumSq/float64(m.count))),
			zap.Int("peak", m.peak),
			zap.Int("samples", m.count))
	}
	m.sumSq, m.count, m.peak, m.last = 0, 0, 0, time.Now()
}
