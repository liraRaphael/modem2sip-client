/*
File: filter_test.go
Description: Tests of the individual filters, the stream reader and the Call pipeline, with helpers that generate test signals.
Authors: liraRaphael and Claude (AI)
*/

package filter

import (
	"bytes"
	"io"
	"math"
	"math/rand/v2"
	"testing"
	"testing/iotest"
	"time"
)

// noise returns n samples of reproducible Gaussian noise.
func noise(seed uint64, n int, amplitude float64) []int16 {
	r := rand.New(rand.NewPCG(seed, 1))
	out := make([]int16, n)
	for i := range out {
		out[i] = clamp(r.NormFloat64() * amplitude)
	}
	return out
}

// tone returns n samples of a sine wave.
func tone(n int, frequency, amplitude float64) []int16 {
	out := make([]int16, n)
	for i := range out {
		out[i] = clamp(amplitude * math.Sin(2*math.Pi*frequency*float64(i)/SampleRate))
	}
	return out
}

// rms returns the root mean square level of x.
func rms(x []int16) float64 {
	var sum float64
	for _, v := range x {
		sum += float64(v) * float64(v)
	}
	return math.Sqrt(sum / float64(len(x)))
}

// process runs a copy of x through f in frames of 20 ms.
func process(f Filter, x []int16) []int16 {
	out := append([]int16(nil), x...)
	for i := 0; i < len(out); i += 160 {
		f.Process(out[i:min(i+160, len(out))])
	}
	return out
}

// TestHighPass verifies that mains hum is removed and voice frequencies pass.
func TestHighPass(t *testing.T) {
	for _, test := range []struct{ frequency, low, high float64 }{
		{50, 0, 0.1},
		{1000, 0.95, 1.05},
	} {
		in := tone(SampleRate, test.frequency, 8000)
		gain := rms(process(NewHighPass(0), in)[4000:]) / rms(in[4000:])
		if gain < test.low || gain > test.high {
			t.Errorf("gain at %v Hz = %.3f", test.frequency, gain)
		}
	}
}

// TestGainControl verifies that speech is brought to the target level and silence is left alone.
func TestGainControl(t *testing.T) {
	for _, test := range []struct{ in, low, high float64 }{
		{2000, 3500, 4500},  // raised
		{20000, 3500, 4500}, // lowered
		{100, 65, 75},       // silence is left alone
	} {
		in := tone(5*SampleRate, 500, test.in)
		// Pauses, as in speech: a steady tone is not taken for voice.
		for i := range in {
			if i%8000 >= 6000 {
				in[i] = 0
			}
		}
		out := process(NewGainControl(GainConfig{}), in)
		if got := rms(out[4*SampleRate+1600 : 4*SampleRate+6000]); got < test.low || got > test.high {
			t.Errorf("amplitude %v: output RMS = %.0f", test.in, got)
		}
	}
}

// TestNoiseSuppressor verifies that steady noise is attenuated while speech is preserved.
func TestNoiseSuppressor(t *testing.T) {
	const n = 6 * SampleRate
	in := noise(1, n, 500)
	speech := tone(n, 700, 6000)
	// Bursts of 300 ms in every 600 ms, after 2 s of noise alone.
	for i := 2 * SampleRate; i < n; i++ {
		if (i/2400)%2 == 0 {
			in[i] += speech[i]
		}
	}
	out := process(NewNoiseSuppressor(NoiseConfig{}), in)

	if ratio := rms(out[SampleRate:2*SampleRate]) / rms(in[SampleRate:2*SampleRate]); ratio > 0.35 {
		t.Errorf("noise kept = %.2f", ratio)
	}
	// The output is 256 samples late.
	start := 16 * 2400
	if ratio := rms(out[start+256:start+2400]) / rms(in[start:start+2144]); ratio < 0.85 {
		t.Errorf("speech kept = %.2f", ratio)
	}
}

// echoOf delays and attenuates sent, as a phone line would.
func echoOf(sent []int16, delay int) []int16 {
	out := make([]int16, len(sent))
	for i := delay; i < len(out); i++ {
		v := 0.4 * float64(sent[i-delay])
		if i > delay+20 {
			v -= 0.2 * float64(sent[i-delay-20])
		}
		out[i] = clamp(v)
	}
	return out
}

// TestEchoCanceller verifies echo removal before, during and after both sides talk at once.
func TestEchoCanceller(t *testing.T) {
	const n = 8 * SampleRate
	sent := noise(1, n, 4000)
	echo := echoOf(sent, 900)
	near := noise(2, n, 3000)

	received := append([]int16(nil), echo...)
	for i := 4 * SampleRate; i < 6*SampleRate; i++ { // both sides talking
		received[i] = clamp(float64(echo[i]) + float64(near[i]))
	}

	e := NewEchoCanceller(EchoConfig{Delay: 100 * time.Millisecond, Tail: 64 * time.Millisecond})
	out := append([]int16(nil), received...)
	for i := 0; i < n; i += 160 {
		e.Reference(sent[i : i+160])
		e.Process(out[i : i+160])
	}

	residual := func(from, to int, want []int16) float64 {
		diff := make([]int16, to-from)
		for i := range diff {
			diff[i] = out[from+i]
			if want != nil {
				diff[i] -= want[from+i]
			}
		}
		return rms(diff) / rms(echo[from:to])
	}

	if r := residual(3*SampleRate, 4*SampleRate, nil); r > 0.05 {
		t.Errorf("echo left = %.3f", r)
	}
	if r := residual(4*SampleRate, 6*SampleRate, near); r > 0.2 {
		t.Errorf("error while both talk = %.3f", r)
	}
	if r := residual(7*SampleRate, n, nil); r > 0.05 {
		t.Errorf("echo left after both talked = %.3f", r)
	}
}

// TestEchoCancellerWithoutReference verifies that audio is unchanged when nothing was sent.
func TestEchoCancellerWithoutReference(t *testing.T) {
	in := noise(1, SampleRate, 3000)
	out := process(NewEchoCanceller(EchoConfig{Delay: 12500 * time.Microsecond, Tail: 32 * time.Millisecond}), in)
	for i := range in {
		if in[i] != out[i] {
			t.Fatalf("sample %d changed: %d to %d", i, in[i], out[i])
		}
	}
}

// TestReader verifies that the reader keeps data intact when samples are split between reads.
func TestReader(t *testing.T) {
	unchanged := filterFunc(func([]int16) {})
	data := make([]byte, 1000)
	for i := range data {
		data[i] = byte(i * 7)
	}

	for _, format := range []Format{PCM16, PCMU8} {
		// One byte at a time splits 16-bit samples between reads.
		got, err := io.ReadAll(NewReader(iotest.OneByteReader(bytes.NewReader(data)), format, unchanged))
		if err != nil || !bytes.Equal(got, data) {
			t.Errorf("format %d: got %d bytes, %v", format, len(got), err)
		}
	}
}

// TestCall verifies that both directions deliver all the audio, including what the filters held.
func TestCall(t *testing.T) {
	c := NewCall(Config{Echo: EchoConfig{Delay: 10 * time.Millisecond}})
	data := make([]byte, 3200)

	for name, stream := range map[string]io.Reader{
		"send":    c.Send(bytes.NewReader(data)),
		"receive": c.Receive(bytes.NewReader(data)),
	} {
		got, err := io.ReadAll(stream)
		// The audio held by the noise suppressor comes out at the end.
		if err != nil || !bytes.Equal(got, make([]byte, len(data)+2*windowSize)) {
			t.Errorf("%s: silence gave %d bytes, %v", name, len(got), err)
		}
	}
}
