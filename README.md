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
| Linux | PulseAudio / PipeWire, pure Go | planned |
| Windows | WASAPI shared mode | planned |

Elsewhere, iOS included, `Open` returns `ErrUnsupported`. Capturing what the system plays
(loopback) is not supported yet.

On macOS the first capture prompts for microphone access for the app that
launched the program, such as your terminal. macOS itself delivers silence
until access is granted, so go-mic checks: `Open` returns
`ErrPermissionDenied` once access was refused, and `Err` reports it if the
user refuses the prompt `Open` raised. Expect about half a second of silence after `Open` too, while the device
starts.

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
