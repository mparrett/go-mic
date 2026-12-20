//go:build linux && !android && (amd64 || arm64 || 386 || arm || loong64 || ppc64le || riscv64 || s390x)

package mic

import (
	"fmt"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/ebitengine/purego"
)

// The Linux backend: ALSA's "default" capture device through libasound,
// loaded at run time with purego, so still no cgo. On a desktop the default
// device is PipeWire's or PulseAudio's ALSA plugin, so this covers all
// three; it is shared, and the sound server resamples to the rate asked.
// The architectures are those purego supports on Linux without cgo.
//
// A goroutine waits on the device and reads what arrived into the ring.
// Importing purego makes a Linux binary link libc dynamically, so a binary
// that uses go-mic is not static.

const (
	alsaLib = "libasound.so.2"

	pcmStreamCapture    = 1
	pcmNonblock         = 1
	pcmFormatFloatLE    = 14
	pcmStatePrepared    = 2 // SND_PCM_STATE_PREPARED
	pcmAccessRWInter    = 3
	alsaRate            = 48000  // what PipeWire and PulseAudio run at by default
	alsaLatencyUs       = 100000 // the device buffer: 100 ms
	alsaWaitMs          = 100    // how often the reader checks for Close
	readBlocksPerSecond = 50     // 20 ms reads, as on macOS
)

// Negative errno values ALSA returns.
const (
	ePERM    = 1
	eNOENT   = 2
	eAGAIN   = 11
	eACCES   = 13
	eNODEV   = 19
	ePIPE    = 32
	eSTRPIPE = 86
)

var (
	alsaOnce sync.Once
	alsaErr  error

	sndPcmOpen      func(pcm *uintptr, name string, stream, mode int32) int32
	sndPcmSetParams func(pcm uintptr, format, access int32, channels, rate uint32, softResample int32, latencyUs uint32) int32
	sndPcmStart     func(pcm uintptr) int32
	sndPcmWait      func(pcm uintptr, timeoutMs int32) int32
	sndPcmReadi     func(pcm uintptr, buf unsafe.Pointer, frames uint) int // snd_pcm_sframes_t is a C long
	sndPcmRecover   func(pcm uintptr, err, silent int32) int32
	sndPcmClose     func(pcm uintptr) int32
	sndPcmState     func(pcm uintptr) int32
	sndStrerror     func(err int32) string
)

func loadALSA() error {
	alsaOnce.Do(func() {
		lib, err := purego.Dlopen(alsaLib, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			alsaErr = fmt.Errorf("%w: could not load %s (install alsa-lib, or libasound2): %v", ErrUnsupported, alsaLib, err)
			return
		}
		purego.RegisterLibFunc(&sndPcmOpen, lib, "snd_pcm_open")
		purego.RegisterLibFunc(&sndPcmSetParams, lib, "snd_pcm_set_params")
		purego.RegisterLibFunc(&sndPcmStart, lib, "snd_pcm_start")
		purego.RegisterLibFunc(&sndPcmWait, lib, "snd_pcm_wait")
		purego.RegisterLibFunc(&sndPcmReadi, lib, "snd_pcm_readi")
		purego.RegisterLibFunc(&sndPcmRecover, lib, "snd_pcm_recover")
		purego.RegisterLibFunc(&sndPcmClose, lib, "snd_pcm_close")
		purego.RegisterLibFunc(&sndPcmState, lib, "snd_pcm_state")
		purego.RegisterLibFunc(&sndStrerror, lib, "snd_strerror")
	})
	return alsaErr
}

func alsaError(what string, code int32) error {
	return fmt.Errorf("mic: %s: %s (%d)", what, sndStrerror(code), code)
}

func open(cfg Config) (*Stream, error) {
	if err := loadALSA(); err != nil {
		return nil, err
	}
	cfg, err := cfg.normalize(alsaRate)
	if err != nil {
		return nil, err
	}
	var pcm uintptr
	if st := sndPcmOpen(&pcm, "default", pcmStreamCapture, pcmNonblock); st < 0 {
		switch -st {
		case eNOENT, eNODEV:
			return nil, fmt.Errorf("%w: %v", ErrNoDevice, alsaError("open the default capture device", st))
		case eACCES, ePERM:
			return nil, fmt.Errorf("%w: %v", ErrPermissionDenied, alsaError("open the default capture device", st))
		}
		return nil, alsaError("open the default capture device", st)
	}
	// soft_resample lets ALSA's plug layer convert when the device can't do
	// the format or rate itself.
	if st := sndPcmSetParams(pcm, pcmFormatFloatLE, pcmAccessRWInter, uint32(cfg.Channels), alsaRate, 1, alsaLatencyUs); st < 0 {
		sndPcmClose(pcm)
		return nil, alsaError("configure capture", st)
	}
	if st := sndPcmStart(pcm); st < 0 {
		sndPcmClose(pcm)
		return nil, alsaError("start capture", st)
	}
	s := &Stream{rate: alsaRate, channels: cfg.Channels, ring: newRing(cfg.Buffer, cfg.Channels)}
	var stop atomic.Bool
	done := make(chan struct{})
	go readALSA(s, pcm, &stop, done)
	s.closeFn = func() error {
		stop.Store(true)
		<-done // the reader is out of libasound before the device closes
		if st := sndPcmClose(pcm); st < 0 {
			return alsaError("close", st)
		}
		return nil
	}
	return s, nil
}

// readALSA runs until stop: it waits for frames and copies them to the ring.
// An overrun (the device's buffer filled) is recovered from; anything else
// ends capture, and Err reports it.
func readALSA(s *Stream, pcm uintptr, stop *atomic.Bool, done chan struct{}) {
	defer close(done)
	frames := max(1, s.rate/readBlocksPerSecond)
	buf := make([]float32, frames*s.channels)
	for !stop.Load() {
		if st := sndPcmWait(pcm, alsaWaitMs); st < 0 && !recoverALSA(s, pcm, st) {
			return
		}
		n := sndPcmReadi(pcm, unsafe.Pointer(&buf[0]), uint(frames))
		switch {
		case n > 0:
			s.ring.write(buf[:n*s.channels])
		case n == 0 || n == -eAGAIN:
		default:
			if !recoverALSA(s, pcm, int32(n)) {
				return
			}
		}
	}
}

// recoverALSA restarts capture after an overrun or a suspend, or records why
// it can't. It reports whether capture goes on.
func recoverALSA(s *Stream, pcm uintptr, code int32) bool {
	if -code != ePIPE && -code != eSTRPIPE {
		s.fail(alsaError("capture", code))
		return false
	}
	if st := sndPcmRecover(pcm, code, 1); st < 0 {
		s.fail(alsaError("recover capture", st))
		return false
	}
	// After an overrun recover leaves the stream PREPARED, and capture must
	// be started again. After a suspend it may have resumed the stream to
	// RUNNING, where start would fail.
	if sndPcmState(pcm) != pcmStatePrepared {
		return true
	}
	if st := sndPcmStart(pcm); st < 0 {
		s.fail(alsaError("restart capture", st))
		return false
	}
	return true
}
