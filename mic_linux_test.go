//go:build linux && !android && (amd64 || arm64 || 386 || arm || loong64 || ppc64le || riscv64 || s390x)

package mic

import (
	"errors"
	"fmt"
	"math"
	"os"
	"testing"
	"time"
)

// Captures from ALSA's default device. With no libasound or no device it
// skips, unless GO_MIC_TEST_TONE_RMS is set: CI points the default device at
// ALSA's file plugin playing a tone, and the test then requires the backend
// to deliver it at that RMS. That device has no clock (its slave is ALSA's
// null device), so it delivers far faster than real time, and only the
// level is checked, not the frame count.
func TestALSACapture(t *testing.T) {
	want := os.Getenv("GO_MIC_TEST_TONE_RMS")
	s, err := Open(Config{})
	if want == "" && (errors.Is(err, ErrUnsupported) || errors.Is(err, ErrNoDevice)) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Rate() != alsaRate || s.Channels() != 1 {
		t.Fatalf("rate %d, channels %d", s.Rate(), s.Channels())
	}
	buf := make([]float32, s.Rate())
	var frames int
	var sq float64
	for start := time.Now(); time.Since(start) < time.Second; {
		time.Sleep(50 * time.Millisecond)
		n := s.Read(buf)
		frames += n
		for _, v := range buf[:n] {
			sq += float64(v) * float64(v)
		}
	}
	if err := s.Err(); err != nil {
		t.Fatal(err)
	}
	if frames == 0 {
		t.Fatal("no frames in 1 s")
	}
	rms := math.Sqrt(sq / float64(frames))
	t.Logf("%d frames in 1 s, RMS %.4f", frames, rms)
	if want != "" {
		var w float64
		if _, err := fmt.Sscan(want, &w); err != nil {
			t.Fatal(err)
		}
		if math.Abs(rms-w) > 0.05 {
			t.Errorf("RMS %.4f, want %.4f", rms, w)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	after := s.Frames()
	time.Sleep(50 * time.Millisecond)
	if s.Frames() != after {
		t.Error("frames still arriving after Close")
	}
}
