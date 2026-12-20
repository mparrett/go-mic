# go-mic

<img align="right" width="140" src=".github/logo.png" alt="The Go gopher at a microphone">

[![CI](https://github.com/mparrett/go-mic/actions/workflows/ci.yml/badge.svg)](https://github.com/mparrett/go-mic/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/mparrett/go-mic.svg)](https://pkg.go.dev/github.com/mparrett/go-mic)

Audio capture for Go without cgo, in shared mode: your program listens to the
default input device while other applications keep using it, at whatever rate
the system runs the device.

```go
s, err := mic.Open(mic.Config{}) // mono, default device, device rate
if err != nil {
	log.Fatal(err)
}
defer s.Close()

buf := make([]float32, s.Rate()/10)
for {
	n := s.Read(buf) // never blocks: the frames that arrived since the last Read
	analyse(buf[:n], s.Rate())
	time.Sleep(16 * time.Millisecond)
}
```

It suits programs that want recent audio, such as visualizers, meters and
games. `Read` never blocks, and a reader that falls behind loses the oldest
frames (counted by `Overruns`) rather than stalling capture. Samples are
float32 in [-1, 1]. If capture fails after `Open`, `Err` says why, instead of
`Read` just going quiet.

For exact, unconverted capture instead (a fixed hardware rate, exclusive
device access, unattended recorders), use
[tphakala/go-audio-capture](https://github.com/tphakala/go-audio-capture).

## Platforms

| Platform | Backend | Status |
|---|---|---|
| macOS | AudioQueue input via [purego](https://github.com/ebitengine/purego) | works |
| Browser (js/wasm) | getUserMedia and an AudioWorklet | works |
| Linux | ALSA's default device (PipeWire, PulseAudio or plain ALSA) via purego | works |
| Windows | WASAPI shared mode | planned |

Elsewhere, iOS included, `Open` returns `ErrUnsupported`. Capturing what the system plays
(loopback) is not supported yet.

On macOS the first capture prompts for microphone access for the app that
launched the program, such as your terminal. macOS itself delivers silence
until access is granted, so go-mic checks: `Open` returns
`ErrPermissionDenied` once access was refused, and `Err` reports it if the
user refuses the prompt `Open` raised. Expect about half a second of silence after `Open` too, while the device
starts.

On Linux go-mic loads `libasound.so.2` at run time (alsa-lib, or `libasound2`
on Debian and Ubuntu); without it `Open` returns `ErrUnsupported`. It
captures from ALSA's default device at 48 kHz, which on a desktop is
PipeWire or PulseAudio, so the sound server picks the microphone. Loading
a library this way makes a Linux binary that uses go-mic link libc
dynamically, so it isn't static.

In a browser, `Open` returns at once: the permission prompt and the
worklet load finish later, so `Frames` stays 0 until audio flows, and `Err`
reports a refusal as `ErrPermissionDenied`. Frames arrive only while your
program yields to the page (sleeps, waits on a channel, or returns from a
callback, as a game's frame loop does). The page needs https or localhost,
and no cross-origin isolation. The audio starts on the page's first click or
key press if the browser holds it until a user gesture.

## Try it

```sh
go run github.com/mparrett/go-mic/cmd/micmeter@latest -s 5
```

prints the input level for five seconds.

## Status

Early: the API may change before v1.0.0.

## Credits

The Go gopher was designed by [Renée French](https://reneefrench.blogspot.com/)
and is licensed under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/);
the logo is a variant of it.
