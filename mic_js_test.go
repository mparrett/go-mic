//go:build js && wasm

package mic

import (
	"errors"
	"syscall/js"
	"testing"
	"time"
)

// A stand-in browser, in node: an AudioContext whose worklet loads, a
// getUserMedia that a test resolves or rejects, and a record of what the
// backend did to them.
const fakeBrowser = `
(() => {
  const B = globalThis.__fake = { nodes: [], contexts: [], listeners: new Set(), stopped: 0, gum: null };
  class Node { connect(n) { return n; } disconnect() { this.disconnected = true; } }
  globalThis.AudioWorkletNode = class extends Node {
    constructor(ctx, name, opts) { super(); this.opts = opts; this.posted = [];
      this.port = { onmessage: null, postMessage: (m) => this.posted.push(m) }; B.nodes.push(this); }
  };
  globalThis.AudioContext = class {
    constructor() { this.sampleRate = 48000; this.state = 'suspended'; this.destination = new Node();
      this.audioWorklet = { addModule: () => B.modPending ? new Promise(() => {}) : B.modFail ? Promise.reject(new Error('blocked by CSP')) : Promise.resolve() };
      B.contexts.push(this); }
    createMediaStreamSource() { return new Node(); }
    createGain() { const g = new Node(); g.gain = {}; return g; }
    resume() { this.state = 'running'; return Promise.resolve(); }
    close() { this.state = 'closed'; return Promise.resolve(); }
  };
  class Track extends EventTarget { stop() { B.stopped++; } }
  B.stream = () => { const tracks = [new Track(), new Track()]; return { getTracks: () => tracks }; };
  // The browser ends a track, as on an unplug, from the event loop.
  B.end = (stream) => setTimeout(() => { for (const t of stream.getTracks()) t.dispatchEvent(new Event('ended')); }, 0);
  Object.defineProperty(globalThis, 'navigator', { configurable: true, value: { mediaDevices: {
    getUserMedia: () => new Promise((res, rej) => { B.gum = { res, rej }; }) } } });
  globalThis.document = { addEventListener: (e, f) => B.listeners.add(f), removeEventListener: (e, f) => B.listeners.delete(f) };
  // Delivers one block to the newest worklet node, from the event loop.
  B.deliver = (samples) => setTimeout(() => { const n = B.nodes[B.nodes.length - 1];
    if (n.port.onmessage) n.port.onmessage({ data: new Float32Array(samples) }); }, 0);
})();
`

func fake(t *testing.T) js.Value {
	t.Helper()
	js.Global().Call("eval", fakeBrowser)
	return js.Global().Get("__fake")
}

// yield lets the event loop run promises and timers.
func yield() { time.Sleep(20 * time.Millisecond) }

func TestBrowserCaptureReadsBlocksAndCloses(t *testing.T) {
	b := fake(t)
	s, err := Open(Config{Channels: 2})
	if err != nil {
		t.Fatal(err)
	}
	if s.Rate() != 48000 || s.Frames() != 0 {
		t.Fatalf("rate %d, frames %d before access", s.Rate(), s.Frames())
	}
	b.Get("gum").Call("res", b.Call("stream"))
	yield()
	node := b.Get("nodes").Index(0)
	if got := node.Get("opts").Get("channelCount").Int(); got != 2 {
		t.Fatalf("worklet channelCount %d", got)
	}
	if b.Get("contexts").Index(0).Get("state").String() != "running" {
		t.Error("context not resumed")
	}
	b.Call("deliver", []any{0.5, -0.5, 0.25, -0.25})
	yield()
	buf := make([]float32, 8)
	if n := s.Read(buf); n != 2 || buf[0] != 0.5 || buf[3] != -0.25 {
		t.Fatalf("Read %d frames: %v", n, buf[:4])
	}
	if err := s.Err(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	b.Call("deliver", []any{1, 1})
	yield()
	if s.Frames() != 2 {
		t.Errorf("frames after Close: %d", s.Frames())
	}
	if b.Get("stopped").Int() != 2 || b.Get("listeners").Get("size").Int() != 0 ||
		b.Get("contexts").Index(0).Get("state").String() != "closed" || node.Get("posted").Length() != 1 {
		t.Error("Close left tracks, listeners, the context or the worklet running")
	}
}

func TestBrowserRefusalsReachErr(t *testing.T) {
	for name, want := range map[string]error{
		"NotAllowedError": ErrPermissionDenied,
		"NotFoundError":   ErrNoDevice,
	} {
		b := fake(t)
		s, err := Open(Config{})
		if err != nil {
			t.Fatal(err)
		}
		reason := js.Global().Get("Error").New("no")
		reason.Set("name", name)
		b.Get("gum").Call("rej", reason)
		yield()
		if err := s.Err(); !errors.Is(err, want) {
			t.Errorf("%s: Err = %v, want %v", name, err, want)
		}
		if b.Get("contexts").Index(0).Get("state").String() != "closed" || b.Get("listeners").Get("size").Int() != 0 {
			t.Errorf("%s: failure left the context or listeners", name)
		}
		s.Close()
	}
}

// Access granted after Close: the tracks that arrive are stopped.
func TestBrowserCloseDuringThePrompt(t *testing.T) {
	b := fake(t)
	s, err := Open(Config{})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	b.Get("gum").Call("res", b.Call("stream"))
	yield()
	if b.Get("stopped").Int() != 2 || b.Get("nodes").Length() != 0 {
		t.Error("tracks granted after Close were kept")
	}
}

// The worklet fails to load, and access is granted afterwards: Err reports
// the failure and the late tracks are stopped, not left recording.
func TestBrowserWorkletFailureStopsLateTracks(t *testing.T) {
	b := fake(t)
	b.Set("modFail", true)
	s, err := Open(Config{})
	if err != nil {
		t.Fatal(err)
	}
	yield()
	if s.Err() == nil {
		t.Fatal("no error after the worklet failed to load")
	}
	b.Get("gum").Call("res", b.Call("stream"))
	yield()
	if b.Get("stopped").Int() != 2 {
		t.Errorf("%d of 2 late tracks stopped", b.Get("stopped").Int())
	}
	s.Close()
}

// The device goes away, during capture or before the worklet has loaded: Err
// says so, everything is released, and what had arrived can still be read.
func TestBrowserTrackEndedReachesErr(t *testing.T) {
	for _, loaded := range []bool{true, false} {
		b := fake(t)
		b.Set("modPending", !loaded)
		s, err := Open(Config{})
		if err != nil {
			t.Fatal(err)
		}
		stream := b.Call("stream")
		b.Get("gum").Call("res", stream)
		yield()
		want := 0
		if loaded {
			b.Call("deliver", []any{0.5, 0.25})
			yield()
			want = 2
		}
		if err := s.Err(); err != nil {
			t.Fatalf("loaded %v: Err before the track ended: %v", loaded, err)
		}
		b.Call("end", stream)
		yield()
		if err := s.Err(); !errors.Is(err, errEnded) {
			t.Errorf("loaded %v: Err = %v, want errEnded", loaded, err)
		}
		if n := s.Read(make([]float32, 8)); n != want {
			t.Errorf("loaded %v: Read %d frames after the end, want %d", loaded, n, want)
		}
		if b.Get("stopped").Int() != 2 || b.Get("listeners").Get("size").Int() != 0 ||
			b.Get("contexts").Index(0).Get("state").String() != "closed" {
			t.Errorf("loaded %v: the ended capture was not released", loaded)
		}
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}
}

func TestBrowserWithoutMediaDevices(t *testing.T) {
	fake(t)
	js.Global().Call("eval", `Object.defineProperty(globalThis, 'navigator', { configurable: true, value: {} })`)
	if _, err := Open(Config{}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Open = %v, want ErrUnsupported", err)
	}
}

// The worklet itself, run in node: it interleaves channels into blocks,
// falls back to channel 0 for a missing one, and stops when told.
func TestWorkletInterleavesBlocks(t *testing.T) {
	js.Global().Call("eval", `
globalThis.AudioWorkletProcessor = class { constructor() { this.port = { posted: [], postMessage(m) { this.posted.push(Array.from(m)); } }; } };
globalThis.registerProcessor = (name, cls) => { globalThis.__worklet = cls; };`)
	js.Global().Call("eval", workletJS)
	p := js.Global().Get("__worklet").New(map[string]any{"processorOptions": map[string]any{"channels": 2, "block": 2}})
	chans := js.Global().Get("Array").New(
		js.Global().Get("Float32Array").New([]any{1, 2, 3}),
		js.Global().Get("Float32Array").New([]any{-1, -2, -3}))
	p.Call("process", []any{chans})
	posted := js.Global().Get("JSON").Call("stringify", p.Get("port").Get("posted")).String()
	if posted != "[[1,-1,2,-2]]" {
		t.Fatalf("posted %s", posted)
	}
	p.Get("port").Call("onmessage", map[string]any{})
	if p.Call("process", []any{chans}).Bool() {
		t.Error("process keeps running after stop")
	}
}
