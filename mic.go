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
	"sync"
)

// ErrUnsupported is returned by Open on a platform with no backend yet.
var ErrUnsupported = errors.New("mic: audio capture is not supported on this platform")

// Config selects what Open captures. The zero value captures mono from the
// default input device at the device's own rate.
type Config struct {
	// Channels is the number of interleaved channels Read returns; 0 means 1.
	// A mono stream from a stereo device is the device's channels mixed down.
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

// Close stops capture and releases the device. It is safe to call twice.
func (s *Stream) Close() error {
	s.once.Do(func() { s.closeErr = s.closeFn() })
	return s.closeErr
}

func (c Config) normalize(rate int) Config {
	if c.Channels <= 0 {
		c.Channels = 1
	}
	if c.Buffer <= 0 {
		c.Buffer = 2 * rate
	}
	return c
}

// Open starts capturing from the default input device.
func Open(cfg Config) (*Stream, error) { return open(cfg) }
