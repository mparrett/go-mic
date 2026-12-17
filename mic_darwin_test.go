//go:build darwin && !ios

package mic

import (
	"errors"
	"testing"
	"time"
)

// Needs an input device; frames arrive (silent ones, without microphone
// permission) whether or not access was granted.
func TestOpenCaptureAndCloseRepeatedly(t *testing.T) {
	for i := range 3 {
		s, err := Open(Config{Channels: 2})
		if errors.Is(err, ErrNoDevice) {
			t.Skip("no input device")
		}
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
		buf := make([]float32, s.Rate()*2)
		n := s.Read(buf)
		if n == 0 || s.Frames() == 0 {
			t.Errorf("open %d: no frames after 200 ms at %d Hz", i, s.Rate())
		}
		if err := s.Err(); err != nil {
			t.Errorf("open %d: capture failed: %v", i, err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatalf("second Close: %v", err)
		}
		after := s.Frames()
		time.Sleep(50 * time.Millisecond)
		if s.Frames() != after {
			t.Errorf("open %d: frames still arriving after Close", i)
		}
	}
}
