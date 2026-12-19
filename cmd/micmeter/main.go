// micmeter prints the input level of the default device for a few seconds:
// a check that capture works, and the way to trigger macOS's microphone
// permission prompt for the terminal.
package main

import (
	"flag"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	mic "github.com/mparrett/go-mic"
)

func main() {
	secs := flag.Float64("s", 5, "seconds to listen")
	ch := flag.Int("ch", 1, "channels")
	flag.Parse()
	s, err := mic.Open(mic.Config{Channels: *ch})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer s.Close()
	fmt.Printf("listening: %d Hz, %d channel(s)\n", s.Rate(), s.Channels())
	buf := make([]float32, s.Rate()*s.Channels())
	var total uint64
	var peakAll float64
	end := time.Now().Add(time.Duration(*secs * float64(time.Second)))
	for time.Now().Before(end) {
		time.Sleep(100 * time.Millisecond)
		n := s.Read(buf)
		total += uint64(n)
		var sq, peak float64
		for _, v := range buf[:n*s.Channels()] {
			f := float64(v)
			sq += f * f
			peak = max(peak, math.Abs(f))
		}
		peakAll = max(peakAll, peak)
		rms := 0.0
		if n > 0 {
			rms = math.Sqrt(sq / float64(n*s.Channels()))
		}
		db := 20 * math.Log10(max(rms, 1e-6))
		bar := int(max(0, (db+60)/60*40))
		fmt.Printf("\r%6d frames  %6.1f dBFS  %-40s", n, db, strings.Repeat("#", bar))
	}
	fmt.Printf("\n%d frames in %.1f s (%.0f/s), peak %.3f, %d overrun\n", total, *secs, float64(total) / *secs, peakAll, s.Overruns())
	if err := s.Err(); err != nil {
		// Nonzero, as when Open fails, so a script can tell a refused or
		// failed capture from a quiet one.
		fmt.Fprintln(os.Stderr, err)
		s.Close() // os.Exit skips the deferred one
		os.Exit(1)
	} else if peakAll == 0 {
		fmt.Println("all silence: is the input muted, the wrong device the default, or the access prompt still open?")
	}
}
