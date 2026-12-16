# go-mic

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
float32 in [-1, 1].

For exact, unconverted capture instead (a fixed hardware rate, exclusive
device access, unattended recorders), use
[tphakala/go-audio-capture](https://github.com/tphakala/go-audio-capture).

## Platforms

| Platform | Backend | Status |
|---|---|---|
| macOS | AudioQueue input via [purego](https://github.com/ebitengine/purego) | works |
| Linux | PulseAudio / PipeWire, pure Go | planned |
| Windows | WASAPI shared mode | planned |

Elsewhere `Open` returns `ErrUnsupported`. Capturing what the system plays
(loopback) is not supported yet.

On macOS the first capture prompts for microphone access for the app that
launched the program, such as your terminal. Until access is granted, and
after it is refused, macOS delivers silence rather than an error.

## Try it

```sh
go run github.com/mparrett/go-mic/cmd/micmeter@latest -s 5
```

prints the input level for five seconds.

## Status

Early: the API may change before v1.0.0.
