// Package mic captures audio from the system's default input device, without
// cgo, in shared mode: other applications keep using the device, and the
// stream runs at whatever rate the system has it at.
//
// It is built for consumers that want recent audio, such as visualizers,
// meters and games: Read never blocks, and a reader that falls behind loses
// the oldest frames rather than stalling capture. For exact, unconverted
// capture (a fixed hardware rate, exclusive device access), see
// github.com/tphakala/go-audio-capture.
package mic

import (
	"errors"
	"fmt"
	"sync"
)

var (
	// ErrUnsupported is returned by Open on a platform with no backend yet.
	ErrUnsupported = errors.New("mic: audio capture is not supported on this platform")
	// ErrNoDevice is returned by Open when the system has no input device.
	ErrNoDevice = errors.New("mic: no input device")
	// ErrPermissionDenied is returned by Open, or reported by Err, when the
	// user or a policy refused this program microphone access. On macOS the
	// grant belongs to the app that launched the program, such as the
	// terminal: System Settings > Privacy & Security > Microphone.
	ErrPermissionDenied = errors.New("mic: microphone access was refused (on macOS: System Settings > Privacy & Security > Microphone, for the app that launched this program)")
)

// Limits on Config, well past any real use; they keep the ring's size
// arithmetic and the backends' 32-bit fields from overflowing.
const (
	maxChannels      = 64
	maxBufferSamples = 1 << 28 // frames × channels: 1 GiB of float32
	minRate          = 1000    // Hz, below the 8 kHz of the slowest real devices
	maxRate          = 1 << 20 // Hz, past the 768 kHz of the fastest interfaces
)

// Config selects what Open captures. The zero value captures mono from the
// default input device at the device's own rate.
type Config struct {
	// Channels is the number of interleaved channels Read returns; 0 means 1,
	// at most 64. A mono stream from a stereo device is the device's channels
	// mixed down.
	Channels int
	// Buffer is how many frames the stream holds for a reader that falls
	// behind; 0 means about two seconds.
	Buffer int
}

// Stream is a running capture.
type Stream struct {
	rate     int
	channels int
	ring     ring
	closeFn  func() error
	once     sync.Once
	closeErr error

	errMu sync.Mutex
	err   error
	// pending, set by a backend while a permission prompt is open, reports
	// a refusal, and done once the prompt is answered.
	pending func() (err error, done bool)
}

// Rate is the frame rate of what Read returns.
func (s *Stream) Rate() int { return s.rate }

// Channels is the number of interleaved channels per frame.
func (s *Stream) Channels() int { return s.channels }

// Read copies up to len(dst)/Channels frames that arrived since the last
// Read, oldest first, as interleaved float32 samples in [-1, 1], and returns
// the number of frames. It never blocks: 0 means nothing new yet.
func (s *Stream) Read(dst []float32) int { return s.ring.read(dst) }

// Overruns counts the frames the stream dropped because Read fell more than
// Buffer frames behind.
func (s *Stream) Overruns() uint64 { return s.ring.overrunFrames() }

// Frames counts every frame captured since Open, read or not.
func (s *Stream) Frames() uint64 { return s.ring.writtenFrames() }

// Err reports a failure that stopped or degraded capture after Open, such as
// the backend losing its buffers, or ErrPermissionDenied when the user
// refuses the access prompt that Open raised; nil while capture is healthy.
// Read keeps returning what arrived before it.
func (s *Stream) Err() error {
	s.errMu.Lock()
	defer s.errMu.Unlock()
	if s.err == nil && s.pending != nil {
		err, done := s.pending()
		if err != nil {
			s.err = err
		}
		if done {
			s.pending = nil
		}
	}
	return s.err
}

// fail records the first capture failure for Err.
func (s *Stream) fail(err error) {
	s.errMu.Lock()
	defer s.errMu.Unlock()
	if s.err == nil {
		s.err = err
	}
}

// Close stops capture and releases the device. It is safe to call twice.
func (s *Stream) Close() error {
	s.once.Do(func() { s.closeErr = s.closeFn() })
	return s.closeErr
}

// normalize fills in defaults for a device at rate, and rejects dimensions
// that are negative or too large to allocate. A device rate of 0 would make
// the default ring empty, and the ring divides by its length.
func (c Config) normalize(rate int) (Config, error) {
	if rate < minRate || rate > maxRate {
		return c, fmt.Errorf("mic: device rate %d Hz is outside %d..%d", rate, minRate, maxRate)
	}
	if c.Channels < 0 || c.Channels > maxChannels {
		return c, fmt.Errorf("mic: Config.Channels %d is outside 0..%d", c.Channels, maxChannels)
	}
	if c.Channels == 0 {
		c.Channels = 1
	}
	if c.Buffer < 0 {
		return c, fmt.Errorf("mic: Config.Buffer %d is negative", c.Buffer)
	}
	if c.Buffer == 0 {
		c.Buffer = 2 * rate
	}
	if c.Buffer > maxBufferSamples/c.Channels {
		return c, fmt.Errorf("mic: Config.Buffer %d frames × %d channels exceeds %d samples", c.Buffer, c.Channels, maxBufferSamples)
	}
	return c, nil
}

// Open starts capturing from the default input device.
func Open(cfg Config) (*Stream, error) { return open(cfg) }
