package mic

import "sync"

// ring holds the newest frames the backend wrote. The backend's capture
// thread writes, Read drains; a mutex is enough at callback rates (tens to
// hundreds of calls a second), and keeps the overrun bookkeeping simple.
type ring struct {
	mu       sync.Mutex
	buf      []float32 // capacity frames * ch samples
	ch       int
	written  uint64 // frames, ever
	consumed uint64 // frames, ever
	overrun  uint64 // frames dropped
}

func newRing(frames, ch int) ring { return ring{buf: make([]float32, frames*ch), ch: ch} }

func (r *ring) frames() uint64 { return uint64(len(r.buf) / r.ch) }

// write appends interleaved samples; a partial trailing frame is dropped.
// Frames the reader has not consumed and the ring no longer holds count as
// overrun here, when they are lost, so Overruns is current without a Read.
func (r *ring) write(src []float32) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := len(src) / r.ch
	capf := r.frames()
	if uint64(n) > capf {
		// More than the ring holds in one write: only the newest fit.
		src = src[(uint64(n)-capf)*uint64(r.ch):]
		r.written += uint64(n) - capf
		n = int(capf)
	}
	for i := 0; i < n; {
		at := int(r.written%capf) * r.ch
		k := copy(r.buf[at:], src[i*r.ch:n*r.ch]) / r.ch
		i += k
		r.written += uint64(k)
	}
	if behind := r.written - r.consumed; behind > capf {
		r.overrun += behind - capf
		r.consumed = r.written - capf
	}
}

func (r *ring) read(dst []float32) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	capf := r.frames()
	n := min(r.written-r.consumed, uint64(len(dst)/r.ch))
	for done := uint64(0); done < n; {
		at := int(r.consumed%capf) * r.ch
		end := min(len(r.buf), at+int(n-done)*r.ch)
		k := copy(dst[int(done)*r.ch:], r.buf[at:end]) / r.ch
		done += uint64(k)
		r.consumed += uint64(k)
	}
	return int(n)
}

func (r *ring) overrunFrames() uint64 { r.mu.Lock(); defer r.mu.Unlock(); return r.overrun }
func (r *ring) writtenFrames() uint64 { r.mu.Lock(); defer r.mu.Unlock(); return r.written }
