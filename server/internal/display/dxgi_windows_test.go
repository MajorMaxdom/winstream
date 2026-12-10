package display

import (
	"sync"
	"syscall"
	"testing"
	"unsafe"
)

// fakeObj is a COM object with a single method (index 0).
type fakeObj struct{ vtbl *[1]uintptr }

// During a COM call the stack of the goroutine can grow and move. Result pointers have to arrive anyway
// (that is what comCall needs //go:uintptrescapes for). The callback forces the move.
func TestComCallSurvivesStackMove(t *testing.T) {
	cb := syscall.NewCallback(func(_, out uintptr) uintptr { // like Windows: only the bare address, not a Go pointer
		growStack(64)
		**(**uintptr)(unsafe.Pointer(&out)) = 42
		return 0
	})
	obj := &fakeObj{&[1]uintptr{cb}}
	var wg sync.WaitGroup
	var mu sync.Mutex
	lost := 0
	for range 200 {
		wg.Go(func() { // new goroutine = small stack
			var got uintptr
			comCall(unsafe.Pointer(obj), 0, uintptr(unsafe.Pointer(&got)))
			if got != 42 {
				mu.Lock()
				lost++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if lost > 0 {
		t.Fatalf("%d of 200 results lost", lost)
	}
}

//go:noinline
func growStack(n int) byte {
	var b [1024]byte
	b[n] = byte(n)
	if n == 0 {
		return b[0]
	}
	return growStack(n-1) + b[n]
}
