package mic

import (
	"slices"
	"testing"
)

func seq(from, n int) []float32 {
	s := make([]float32, n)
	for i := range s {
		s[i] = float32(from + i)
	}
	return s
}

func TestRingReadsInOrderAcrossTheWrap(t *testing.T) {
	r := newRing(4, 1)
	dst := make([]float32, 8)
	r.write(seq(0, 3))
	if n := r.read(dst); n != 3 || !slices.Equal(dst[:3], seq(0, 3)) {
		t.Fatalf("first read %d %v", n, dst[:n])
	}
	r.write(seq(3, 3)) // wraps
	if n := r.read(dst); n != 3 || !slices.Equal(dst[:3], seq(3, 3)) {
		t.Fatalf("wrapped read %d %v", n, dst[:n])
	}
	if n := r.read(dst); n != 0 {
		t.Fatalf("empty read returned %d", n)
	}
}

func TestRingKeepsTheNewestOnOverrun(t *testing.T) {
	r := newRing(4, 1)
	r.write(seq(0, 3))
	r.write(seq(3, 4)) // 7 written, 4 held
	dst := make([]float32, 8)
	if n := r.read(dst); n != 4 || !slices.Equal(dst[:4], seq(3, 4)) {
		t.Fatalf("read %d %v, want 3..6", n, dst[:n])
	}
	if r.overrunFrames() != 3 {
		t.Fatalf("overrun %d, want 3", r.overrunFrames())
	}
	r.write(seq(0, 10)) // one write larger than the ring
	if n := r.read(dst); n != 4 || !slices.Equal(dst[:4], seq(6, 4)) {
		t.Fatalf("read %d %v, want 6..9", n, dst[:n])
	}
}

func TestRingStereoReadsWholeFrames(t *testing.T) {
	r := newRing(3, 2)
	r.write(seq(0, 6))
	dst := make([]float32, 5) // room for 2 frames, not 2.5
	if n := r.read(dst); n != 2 || !slices.Equal(dst[:4], seq(0, 4)) {
		t.Fatalf("read %d %v", n, dst)
	}
	r.write(seq(6, 4)) // wraps mid-buffer
	dst = make([]float32, 6)
	if n := r.read(dst); n != 3 || !slices.Equal(dst, seq(4, 6)) {
		t.Fatalf("read %d %v, want 4..9", n, dst)
	}
}

func TestRingCountsOverrunsWithoutARead(t *testing.T) {
	r := newRing(2, 1)
	r.write(seq(0, 3))
	if got := r.overrunFrames(); got != 1 {
		t.Fatalf("overrun %d after 3 frames into 2, want 1", got)
	}
	r.write(seq(3, 5)) // one write larger than the ring
	if got := r.overrunFrames(); got != 6 {
		t.Fatalf("overrun %d, want 6", got)
	}
	dst := make([]float32, 4)
	if n := r.read(dst); n != 2 || !slices.Equal(dst[:2], seq(6, 2)) {
		t.Fatalf("read %d %v, want 6..7", n, dst[:n])
	}
	if got := r.overrunFrames(); got != 6 {
		t.Fatalf("overrun %d after read, want still 6", got)
	}
}
