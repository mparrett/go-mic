//go:build js && wasm

package mic

import (
	"errors"
	"fmt"
	"sync"
	"syscall/js"
	"unsafe"
)

// The browser backend, for a Go program compiled to js/wasm and run on the
// page's main thread: getUserMedia feeds an AudioWorklet in an AudioContext
// of its own, and the worklet posts interleaved blocks to a handler here
// that writes the ring. No SharedArrayBuffer, so the page needs no
// cross-origin isolation.
//
// The worklet runs on the audio thread, but its messages, and the promises
// Open starts, are delivered by the page's event loop, which runs only while
// the Go program yields: sleeps, waits on a channel, or returns from a
// callback, as a game's frame loop does. A program that calls Read in a
// tight loop without yielding sees no frames.
//
// Open returns at once. The permission prompt and the worklet load finish
// later: Frames stays 0 until then, and Err reports a refusal
// (ErrPermissionDenied), a missing device (ErrNoDevice), or another failure.
// The context runs at the page's output rate; the browser resamples the
// microphone to it, and its samples can overshoot ±1 slightly. A context created outside a user gesture may start
// suspended, so it resumes on the page's next pointer or key press.

// The worklet interleaves the input's channels into blocks of block frames
// and posts each, transferring its buffer. It stops when told to, so a
// closed stream's processor can be freed.
const workletJS = `
class GoMicCapture extends AudioWorkletProcessor {
  constructor(o) {
    super();
    this.ch = o.processorOptions.channels;
    this.block = o.processorOptions.block;
    this.buf = new Float32Array(this.block * this.ch);
    this.n = 0;
    this.port.onmessage = () => { this.done = true; };
  }
  process(inputs) {
    if (this.done) return false;
    const input = inputs[0];
    if (!input || input.length === 0) return true;
    const ch = this.ch, frames = input[0].length;
    for (let i = 0; i < frames; i++) {
      for (let c = 0; c < ch; c++) this.buf[this.n * ch + c] = (input[c] || input[0])[i];
      if (++this.n === this.block) {
        this.port.postMessage(this.buf, [this.buf.buffer]);
        this.buf = new Float32Array(this.block * ch);
        this.n = 0;
      }
    }
    return true;
  }
}
registerProcessor('go-mic-capture', GoMicCapture);
`

// errRefused says where in a browser access is granted.
var errRefused = fmt.Errorf("%w (allow the microphone for this site in the browser)", ErrPermissionDenied)

// gestureEvents resume a suspended context.
var gestureEvents = []string{"pointerdown", "keydown", "touchend"}

type browserStream struct {
	*Stream
	ctx     js.Value
	mu      sync.Mutex
	closed  bool
	media   js.Value // the MediaStream, once granted
	node    js.Value // the worklet node, once built
	src     js.Value
	mute    js.Value
	onData  js.Func
	resume  js.Func
	onEnded js.Func
	scratch []float32
}

func open(cfg Config) (*Stream, error) {
	g := js.Global()
	ac := g.Get("AudioContext")
	if ac.IsUndefined() {
		ac = g.Get("webkitAudioContext")
	}
	if ac.IsUndefined() || g.Get("AudioWorkletNode").IsUndefined() {
		return nil, fmt.Errorf("%w: this browser has no AudioWorklet", ErrUnsupported)
	}
	nav := g.Get("navigator")
	if nav.IsUndefined() || nav.Get("mediaDevices").IsUndefined() || nav.Get("mediaDevices").Get("getUserMedia").IsUndefined() {
		return nil, fmt.Errorf("%w: navigator.mediaDevices is missing (is the page served over https?)", ErrUnsupported)
	}
	ctx := ac.New()
	rate := ctx.Get("sampleRate").Int()
	cfg, err := cfg.normalize(rate)
	if err != nil {
		closeContext(ctx)
		return nil, err
	}
	s := &browserStream{
		Stream: &Stream{rate: rate, channels: cfg.Channels, ring: newRing(cfg.Buffer, cfg.Channels)},
		ctx:    ctx,
	}
	s.closeFn = s.close
	s.onData = js.FuncOf(s.receive)
	s.resume = js.FuncOf(func(js.Value, []js.Value) any {
		if ctx.Get("state").String() == "suspended" {
			ignoreRejection(ctx.Call("resume"))
		}
		return nil
	})
	s.onEnded = js.FuncOf(s.ended)
	if doc := g.Get("document"); !doc.IsUndefined() {
		for _, ev := range gestureEvents {
			doc.Call("addEventListener", ev, s.resume, true)
		}
	}

	url := g.Get("URL").Call("createObjectURL",
		g.Get("Blob").New([]any{workletJS}, map[string]any{"type": "application/javascript"}))
	mod := ctx.Get("audioWorklet").Call("addModule", url)
	// No processing: echo cancellation, noise suppression and gain control
	// reshape what a meter or visualizer wants to measure.
	media := nav.Get("mediaDevices").Call("getUserMedia", map[string]any{"audio": map[string]any{
		"channelCount":     cfg.Channels,
		"echoCancellation": false,
		"noiseSuppression": false,
		"autoGainControl":  false,
	}})
	// The stream is recorded as soon as it is granted, whatever the worklet
	// does: Promise.all below rejects as soon as addModule does, which can be
	// before or after the grant, and teardown must still stop the tracks.
	var granted js.Func
	granted = js.FuncOf(func(_ js.Value, args []js.Value) any {
		defer func() { go granted.Release() }()
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed {
			stopTracks(args[0]) // granted after Close or a failure
		} else {
			s.media = args[0]
			eachTrack(s.media, func(t js.Value) { t.Call("addEventListener", "ended", s.onEnded) })
		}
		return nil
	})
	media.Call("then", granted, js.Global().Get("Function").Get("prototype"))
	// Exactly one of ok and fail runs. Close doesn't release them, since the
	// promise may settle after it; whichever runs releases both.
	var ok, fail js.Func
	release := func() {
		g.Get("URL").Call("revokeObjectURL", url)
		// Not from inside a callback that is still running.
		go func() { ok.Release(); fail.Release() }()
	}
	ok = js.FuncOf(func(_ js.Value, args []js.Value) any {
		defer release()
		s.connect(args[0].Index(1), cfg.Channels)
		return nil
	})
	fail = js.FuncOf(func(_ js.Value, args []js.Value) any {
		defer release()
		s.failed(args[0])
		return nil
	})
	g.Get("Promise").Call("all", []any{mod, media}).Call("then", ok, fail)
	return s.Stream, nil
}

// connect builds the graph once the worklet loaded and access was granted.
func (s *browserStream) connect(media js.Value, channels int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return // granted, above, stopped the tracks
	}
	s.media = media
	defer func() {
		// A JavaScript exception surfaces as a panic of js.Error.
		if r := recover(); r != nil {
			s.fail(fmt.Errorf("mic: building the capture graph: %v", r))
			s.teardown()
		}
	}()
	ctx := s.ctx
	s.src = ctx.Call("createMediaStreamSource", media)
	s.node = js.Global().Get("AudioWorkletNode").New(ctx, "go-mic-capture", map[string]any{
		"numberOfInputs":        1,
		"numberOfOutputs":       1,
		"outputChannelCount":    []any{1},
		"channelCount":          channels,
		"channelCountMode":      "explicit",
		"channelInterpretation": "speakers",
		"processorOptions": map[string]any{
			"channels": channels,
			"block":    max(128, s.rate/queueBlocksPerSecond),
		},
	})
	s.node.Get("port").Set("onmessage", s.onData)
	s.src.Call("connect", s.node)
	// A worklet nothing pulls may never run: route it to the speakers
	// through silence so the graph keeps it live.
	s.mute = ctx.Call("createGain")
	s.mute.Get("gain").Set("value", 0)
	s.node.Call("connect", s.mute).Call("connect", ctx.Get("destination"))
	if ctx.Get("state").String() == "suspended" {
		ignoreRejection(ctx.Call("resume"))
	}
}

// queueBlocksPerSecond sets the worklet's block size: 20 ms, as on macOS.
const queueBlocksPerSecond = 50

// failed maps a rejection from getUserMedia or addModule to Err.
func (s *browserStream) failed(reason js.Value) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	name, msg := "", reason.String()
	if reason.Type() == js.TypeObject {
		name, msg = str(reason.Get("name")), str(reason.Get("message"))
	}
	switch name {
	case "NotAllowedError", "SecurityError":
		s.fail(errRefused)
	case "NotFoundError", "OverconstrainedError":
		s.fail(ErrNoDevice)
	default:
		s.fail(fmt.Errorf("mic: starting capture: %s: %s", name, msg))
	}
	s.teardown()
}

// receive is the worklet port's onmessage: one interleaved block.
func (s *browserStream) receive(_ js.Value, args []js.Value) any {
	block := args[0].Get("data")
	n := block.Get("length").Int()
	if n == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	if cap(s.scratch) < n {
		s.scratch = make([]float32, n)
	}
	f := s.scratch[:n]
	// wasm is little-endian, like Float32Array on every browser host.
	b := unsafe.Slice((*byte)(unsafe.Pointer(&f[0])), 4*n)
	js.CopyBytesToGo(b, js.Global().Get("Uint8Array").New(
		block.Get("buffer"), block.Get("byteOffset"), block.Get("byteLength")))
	s.ring.write(f)
	return nil
}

// errEnded reports a track the browser ended; stop() doesn't fire the event.
var errEnded = errors.New("mic: the microphone was disconnected or its access was revoked")

// ended is a microphone track's ended event: the device went away or the
// user revoked access. The context keeps running, so without this Read
// would just go quiet.
func (s *browserStream) ended(js.Value, []js.Value) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.fail(errEnded)
		s.teardown()
	}
	return nil
}

func (s *browserStream) close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.teardown()
	return nil
}

// teardown releases everything but the promise callbacks; callers hold mu.
func (s *browserStream) teardown() {
	s.closed = true
	if !s.node.IsUndefined() {
		port := s.node.Get("port")
		port.Set("onmessage", js.Null()) // queued blocks now go nowhere
		port.Call("postMessage", "stop")
		s.node.Call("disconnect")
	}
	if !s.src.IsUndefined() {
		s.src.Call("disconnect")
	}
	if !s.mute.IsUndefined() {
		s.mute.Call("disconnect")
	}
	if !s.media.IsUndefined() {
		eachTrack(s.media, func(t js.Value) { t.Call("removeEventListener", "ended", s.onEnded) })
		stopTracks(s.media)
	}
	if doc := js.Global().Get("document"); !doc.IsUndefined() {
		for _, ev := range gestureEvents {
			doc.Call("removeEventListener", ev, s.resume, true)
		}
	}
	closeContext(s.ctx)
	s.onData.Release()
	s.resume.Release()
	s.onEnded.Release()
}

func eachTrack(media js.Value, f func(track js.Value)) {
	tracks := media.Call("getTracks")
	for i := range tracks.Length() {
		f(tracks.Index(i))
	}
}

func stopTracks(media js.Value) {
	eachTrack(media, func(t js.Value) { t.Call("stop") })
}

func closeContext(ctx js.Value) {
	if ctx.Get("state").String() != "closed" {
		ignoreRejection(ctx.Call("close"))
	}
}

// ignoreRejection attaches a handler that does nothing, so a rejection isn't
// reported as unhandled. Function.prototype is JavaScript's own no-op, which
// unlike a js.Func needs no release and can be called at any later time.
func ignoreRejection(p js.Value) {
	if p.Type() == js.TypeObject && p.Get("catch").Type() == js.TypeFunction {
		p.Call("catch", js.Global().Get("Function").Get("prototype"))
	}
}

func str(v js.Value) string {
	if v.Type() == js.TypeString {
		return v.String()
	}
	return ""
}
