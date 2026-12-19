//go:build darwin && !ios

package mic

import (
	"errors"
	"testing"
	"time"
)

// Needs an input device and access that wasn't refused; frames arrive
// (silent ones while the access prompt is undecided) once it opens.
func TestOpenCaptureAndCloseRepeatedly(t *testing.T) {
	for i := range 3 {
		s, err := Open(Config{Channels: 2})
		if errors.Is(err, ErrNoDevice) {
			t.Skip("no input device")
		}
		if errors.Is(err, ErrPermissionDenied) {
			t.Skip("microphone access refused for this process")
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

// Stands in for TCC: authorization returns each status in turn, then the last.
func fakeAuthorization(t *testing.T, statuses ...int) {
	t.Helper()
	orig := authorization
	t.Cleanup(func() { authorization = orig })
	authorization = func() (int, bool) {
		s := statuses[0]
		if len(statuses) > 1 {
			statuses = statuses[1:]
		}
		return s, true
	}
}

func TestOpenRefusedAccess(t *testing.T) {
	for _, status := range []int{authDenied, authRestricted} {
		fakeAuthorization(t, status)
		s, err := Open(Config{})
		if !errors.Is(err, ErrPermissionDenied) || s != nil {
			t.Fatalf("status %d: Open = %v, %v; want ErrPermissionDenied", status, s, err)
		}
	}
}

// A prompt open at Open and refused later shows up in Err; one granted
// leaves Err nil and stops checking.
func TestErrReportsTheAnswerToThePrompt(t *testing.T) {
	for _, tc := range []struct {
		answer int
		want   error
	}{{authDenied, ErrPermissionDenied}, {authAuthorized, nil}} {
		fakeAuthorization(t, authNotDetermined, authNotDetermined, tc.answer)
		s, err := Open(Config{})
		if errors.Is(err, ErrNoDevice) {
			t.Skip("no input device")
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Err(); err != nil {
			t.Fatalf("Err while the prompt is open: %v", err)
		}
		time.Sleep(authRecheck + 10*time.Millisecond)
		if err := s.Err(); !errors.Is(err, tc.want) {
			t.Errorf("answer %d: Err = %v, want %v", tc.answer, err, tc.want)
		}
		if tc.want == nil && s.pending != nil {
			t.Error("still checking after access was granted")
		}
		s.Close()
	}
}

// On this machine, whatever access is: the real lookup answers.
func TestAVAuthorizationAnswers(t *testing.T) {
	status, ok := avAuthorization()
	if !ok || status < authNotDetermined || status > authAuthorized {
		t.Fatalf("avAuthorization = %d, %v", status, ok)
	}
	t.Logf("microphone access status %d", status)
}
