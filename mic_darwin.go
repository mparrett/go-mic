//go:build darwin && !ios

package mic

import (
	"fmt"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

// The macOS backend: an AudioQueue input on the default input device,
// through purego. AudioQueue is a shared-mode client, so other apps keep the
// device; it runs at the device's nominal rate so nothing is resampled.
//
// The first Open from a process prompts for microphone access (TCC), granted
// to the app that launched it, such as the terminal. Until it is granted, and
// after it is refused, macOS delivers silence rather than an error, so Open
// and Err ask for the access state themselves: see permission_darwin.go.

const (
	formatLinearPCM = 0x6C70636D // 'lpcm'
	flagIsFloat     = 1
	flagIsPacked    = 8

	systemObject         = 1
	propDefaultInput     = 0x64496E20 // 'dIn '
	propNominalRate      = 0x6E737274 // 'nsrt'
	scopeGlobal          = 0x676C6F62 // 'glob'
	elementMain          = 0
	queueBuffers         = 3
	queueBufferPerSecond = 50 // 20 ms buffers
)

type streamDescription struct {
	sampleRate       float64
	formatID         uint32
	formatFlags      uint32
	bytesPerPacket   uint32
	framesPerPacket  uint32
	bytesPerFrame    uint32
	channelsPerFrame uint32
	bitsPerChannel   uint32
	reserved         uint32
}

type queueBuffer struct {
	capacity        uint32
	data            unsafe.Pointer
	size            uint32
	userData        unsafe.Pointer
	packetDescCap   uint32
	packetDescs     unsafe.Pointer
	packetDescCount uint32
}

type propertyAddress struct{ selector, scope, element uint32 }

var (
	loadOnce sync.Once
	loadErr  error

	audioQueueNewInput       func(format *streamDescription, cb uintptr, userData uintptr, runLoop, runLoopMode uintptr, flags uint32, out *uintptr) int32
	audioQueueAllocateBuffer func(aq uintptr, size uint32, out **queueBuffer) int32
	audioQueueEnqueueBuffer  func(aq uintptr, buf *queueBuffer, numDescs uint32, descs uintptr) int32
	audioQueueStart          func(aq uintptr, startTime uintptr) int32
	audioQueueStop           func(aq uintptr, immediate bool) int32
	audioQueueDispose        func(aq uintptr, immediate bool) int32
	audioObjectGetProperty   func(obj uint32, addr *propertyAddress, qualSize uint32, qual uintptr, ioSize *uint32, out unsafe.Pointer) int32

	// One C callback for every stream: purego callbacks are a fixed,
	// never-freed pool, so a callback per Open would leak. It finds its
	// stream through userData, an id rather than a Go pointer.
	inputCallback uintptr
	streamsMu     sync.Mutex
	streams       = map[uintptr]*darwinStream{}
	nextID        uintptr
)

func load() error {
	loadOnce.Do(func() {
		toolbox, err := purego.Dlopen("/System/Library/Frameworks/AudioToolbox.framework/AudioToolbox", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			loadErr = fmt.Errorf("mic: load AudioToolbox: %w", err)
			return
		}
		core, err := purego.Dlopen("/System/Library/Frameworks/CoreAudio.framework/CoreAudio", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			loadErr = fmt.Errorf("mic: load CoreAudio: %w", err)
			return
		}
		purego.RegisterLibFunc(&audioQueueNewInput, toolbox, "AudioQueueNewInput")
		purego.RegisterLibFunc(&audioQueueAllocateBuffer, toolbox, "AudioQueueAllocateBuffer")
		purego.RegisterLibFunc(&audioQueueEnqueueBuffer, toolbox, "AudioQueueEnqueueBuffer")
		purego.RegisterLibFunc(&audioQueueStart, toolbox, "AudioQueueStart")
		purego.RegisterLibFunc(&audioQueueStop, toolbox, "AudioQueueStop")
		purego.RegisterLibFunc(&audioQueueDispose, toolbox, "AudioQueueDispose")
		purego.RegisterLibFunc(&audioObjectGetProperty, core, "AudioObjectGetPropertyData")
		inputCallback = purego.NewCallback(onInput)
	})
	return loadErr
}

type darwinStream struct {
	*Stream
	aq      uintptr
	mu      sync.Mutex // held across stop, so no buffer is re-enqueued after it
	stopped bool
}

// onInput runs on the queue's own thread with each filled buffer.
func onInput(userData uintptr, aq uintptr, buf *queueBuffer, _ uintptr, _ uint32, _ uintptr) {
	streamsMu.Lock()
	s := streams[userData]
	streamsMu.Unlock()
	if s == nil {
		return
	}
	// The queue fills at most the capacity it was given; the cap guards the
	// slice against a size that says otherwise.
	if n := min(buf.size, buf.capacity) / 4; n > 0 {
		s.ring.write(unsafe.Slice((*float32)(buf.data), n))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	// A buffer that fails to requeue leaves circulation; with all of them
	// gone capture stops, and Err says why rather than Read going quiet.
	if st := audioQueueEnqueueBuffer(aq, buf, 0, 0); st != 0 {
		s.fail(osErr("AudioQueueEnqueueBuffer", st))
	}
}

func defaultInputRate() (float64, error) {
	var dev uint32
	size := uint32(4)
	addr := propertyAddress{propDefaultInput, scopeGlobal, elementMain}
	if st := audioObjectGetProperty(systemObject, &addr, 0, 0, &size, unsafe.Pointer(&dev)); st != 0 {
		return 0, osErr("default input device", st)
	}
	if dev == 0 {
		return 0, ErrNoDevice
	}
	var rate float64
	size = 8
	addr = propertyAddress{propNominalRate, scopeGlobal, elementMain}
	if st := audioObjectGetProperty(dev, &addr, 0, 0, &size, unsafe.Pointer(&rate)); st != 0 {
		return 0, osErr("input device rate", st)
	}
	return rate, nil
}

func open(cfg Config) (*Stream, error) {
	if err := load(); err != nil {
		return nil, err
	}
	denied, pending := permissionCheck()
	if denied != nil {
		return nil, denied
	}
	rate, err := defaultInputRate()
	if err != nil {
		return nil, err
	}
	// NaN fails both comparisons, and would convert to an arbitrary int.
	if !(rate >= minRate && rate <= maxRate) {
		return nil, fmt.Errorf("mic: input device reports a rate of %v Hz", rate)
	}
	cfg, err = cfg.normalize(int(rate))
	if err != nil {
		return nil, err
	}
	ch := uint32(cfg.Channels)
	format := streamDescription{
		sampleRate: rate, formatID: formatLinearPCM, formatFlags: flagIsFloat | flagIsPacked,
		bytesPerPacket: 4 * ch, framesPerPacket: 1, bytesPerFrame: 4 * ch,
		channelsPerFrame: ch, bitsPerChannel: 32,
	}
	s := &darwinStream{Stream: &Stream{rate: int(rate), channels: cfg.Channels, ring: newRing(cfg.Buffer, cfg.Channels), pending: pending}}

	streamsMu.Lock()
	nextID++
	id := nextID
	streams[id] = s
	streamsMu.Unlock()
	forget := func() { streamsMu.Lock(); delete(streams, id); streamsMu.Unlock() }

	// A nil run loop: the queue calls back on a thread of its own.
	if st := audioQueueNewInput(&format, inputCallback, id, 0, 0, 0, &s.aq); st != 0 {
		forget()
		return nil, osErr("AudioQueueNewInput", st)
	}
	fail := func(what string, st int32) (*Stream, error) {
		audioQueueDispose(s.aq, true)
		forget()
		return nil, osErr(what, st)
	}
	size := uint32(max(1, int(rate)/queueBufferPerSecond)) * format.bytesPerFrame
	for range queueBuffers {
		var buf *queueBuffer
		if st := audioQueueAllocateBuffer(s.aq, size, &buf); st != 0 {
			return fail("AudioQueueAllocateBuffer", st)
		}
		if st := audioQueueEnqueueBuffer(s.aq, buf, 0, 0); st != 0 {
			return fail("AudioQueueEnqueueBuffer", st)
		}
	}
	if st := audioQueueStart(s.aq, 0); st != 0 {
		return fail("AudioQueueStart", st)
	}
	s.closeFn = func() error {
		s.mu.Lock()
		s.stopped = true
		s.mu.Unlock()
		// Synchronous: no callback runs after this returns.
		st := audioQueueStop(s.aq, true)
		audioQueueDispose(s.aq, true)
		forget()
		if st != 0 {
			return osErr("AudioQueueStop", st)
		}
		return nil
	}
	return s.Stream, nil
}

// osErr names an OSStatus, as its four-character code when it is one.
func osErr(what string, st int32) error {
	u := uint32(st)
	b := []byte{byte(u >> 24), byte(u >> 16), byte(u >> 8), byte(u)}
	for _, c := range b {
		if c < 0x20 || c > 0x7e {
			return fmt.Errorf("mic: %s failed: OSStatus %d", what, st)
		}
	}
	return fmt.Errorf("mic: %s failed: OSStatus '%s'", what, b)
}
