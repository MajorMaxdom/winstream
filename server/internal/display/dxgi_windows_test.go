package display

import (
	"sync"
	"syscall"
	"testing"
	"unsafe"
)

// fakeObj ist ein COM-Objekt mit einer einzigen Methode (Index 0).
type fakeObj struct{ vtbl *[1]uintptr }

// Während eines COM-Aufrufs kann der Stack der Goroutine wachsen und dabei umziehen. Ergebniszeiger müssen
// trotzdem ankommen (dafür braucht comCall //go:uintptrescapes). Der Callback erzwingt den Umzug.
func TestComCallSurvivesStackMove(t *testing.T) {
	cb := syscall.NewCallback(func(_, out uintptr) uintptr { // wie Windows: nur die nackte Adresse, kein Go-Zeiger
		growStack(64)
		**(**uintptr)(unsafe.Pointer(&out)) = 42
		return 0
	})
	obj := &fakeObj{&[1]uintptr{cb}}
	var wg sync.WaitGroup
	var mu sync.Mutex
	lost := 0
	for range 200 {
		wg.Go(func() { // frische Goroutine = kleiner Stack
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
		t.Fatalf("%d von 200 Ergebnissen verloren", lost)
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
