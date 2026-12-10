package audio

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// The browser's microphone is played into a virtual sound card (VB-CABLE, scripts/install-vbcable.ps1). Programs on
// Windows record from its other end.
const (
	cableName   = "VB-Audio Virtual Cable" // interface name, the same in every Windows language
	micFrame    = 2                        // bytes: 48 kHz, mono, 16 bit
	micStart    = 40 * time.Millisecond    // collected before playing, evens out the network
	micMax      = 150 * time.Millisecond   // more than this is skipped, otherwise the delay would stay
	micInDevice = 20 * time.Millisecond
)

var ErrNoCable = errors.New("VB-CABLE is not installed, see scripts/install-vbcable.ps1")

func micBytes(d time.Duration) int { return int(d*Rate/time.Second) * micFrame }

// micBuffer evens out the network. Not safe for concurrent use.
type micBuffer struct {
	b       []byte
	playing bool
}

func (q *micBuffer) add(p []byte) {
	q.b = append(q.b, p[:len(p)/micFrame*micFrame]...)
	if len(q.b) > micBytes(micMax) {
		q.b = q.b[len(q.b)-micBytes(micStart):]
	}
}

// take returns up to n bytes. After running dry it waits until enough has arrived again.
func (q *micBuffer) take(n int) []byte {
	if !q.playing && len(q.b) < micBytes(micStart) {
		return nil
	}
	q.playing = len(q.b) > n
	p := q.b[:min(n, len(q.b))]
	q.b = q.b[len(p):]
	return p
}

// Mic passes on one microphone at a time: whoever switches it on last has it.
type Mic struct {
	mu  sync.Mutex
	cur *micSession
}

type micSession struct {
	mu     sync.Mutex
	buf    micBuffer
	cancel context.CancelFunc
	ended  func(error)
}

// Start takes over the microphone. ended is called once when it stops without stop having been called: another browser
// has taken over (nil) or the device failed.
func (m *Mic) Start(ended func(error)) (write func([]byte), stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &micSession{cancel: cancel, ended: ended}
	m.mu.Lock()
	old := m.cur
	m.cur = s
	m.mu.Unlock()
	if old != nil {
		old.cancel()
		old.ended(nil)
	}
	release := func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.cur != s {
			return false
		}
		m.cur = nil
		return true
	}
	go func() {
		err := s.play(ctx)
		if ctx.Err() == nil && release() {
			s.ended(err)
		}
	}()
	write = func(p []byte) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.buf.add(p)
	}
	return write, func() { release(); cancel() }
}

var (
	iidRenderClient  = syscall.GUID{Data1: 0xF294ACFC, Data2: 0x3146, Data3: 0x4483, Data4: [8]byte{0xA7, 0xBF, 0xAD, 0xDC, 0xA7, 0xC2, 0x60, 0xE2}}
	keyInterfaceName = propertyKey{syscall.GUID{Data1: 0x026E516E, Data2: 0xB814, Data3: 0x414B, Data4: [8]byte{0x83, 0xCD, 0x85, 0x6D, 0x6F, 0xEF, 0x48, 0x22}}, 2}
	keyFriendlyName  = propertyKey{syscall.GUID{Data1: 0xA45C254E, Data2: 0xDF1C, Data3: 0x4EFD, Data4: [8]byte{0x80, 0x20, 0x67, 0xD1, 0x46, 0xA8, 0x50, 0xE0}}, 14}
	procVariantClear = ole32.NewProc("PropVariantClear")
)

type propertyKey struct {
	id  syscall.GUID
	pid uint32
}

const (
	// IMMDeviceEnumerator, IMMDeviceCollection
	mEnumEndpoints   = 3
	mCollectionCount = 3
	mCollectionItem  = 4
	// IMMDevice, IPropertyStore
	mOpenProperties = 4
	mGetValue       = 5
	// IAudioClient
	mBufferSize     = 4
	mCurrentPadding = 6
)

func property(dev *comObj, key *propertyKey) string {
	var store *comObj
	if dev.call(mOpenProperties, 0, uintptr(unsafe.Pointer(&store))) != nil {
		return ""
	}
	defer store.release()
	var v struct { // PROPVARIANT
		vt uint16
		_  [6]byte
		s  *uint16
		_  uintptr
	}
	if store.call(mGetValue, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&v))) != nil {
		return ""
	}
	defer procVariantClear.Call(uintptr(unsafe.Pointer(&v)))
	const lpwstr = 31
	if v.vt != lpwstr || v.s == nil {
		return ""
	}
	return syscall.UTF16ToString(unsafe.Slice(v.s, wlen(v.s)))
}

func wlen(p *uint16) int {
	n := 0
	for *(*uint16)(unsafe.Add(unsafe.Pointer(p), 2*n)) != 0 {
		n++
	}
	return n
}

// withEnumerator runs f on a thread with COM.
func withEnumerator(f func(enum *comObj) error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if r, _, _ := procCoInit.Call(0, 0); int32(r) < 0 {
		return fmt.Errorf("CoInitializeEx: %w", hresult(r))
	}
	defer procCoUninit.Call()
	var enum *comObj
	if r, _, _ := procCoCreate.Call(uintptr(unsafe.Pointer(&clsidEnumerator)), 0, 23, uintptr(unsafe.Pointer(&iidEnumerator)), uintptr(unsafe.Pointer(&enum))); int32(r) < 0 {
		return fmt.Errorf("MMDeviceEnumerator: %w", hresult(r))
	}
	defer enum.release()
	return f(enum)
}

// cable returns the playback end of the virtual sound card.
func cable(enum *comObj) (*comObj, error) {
	var list *comObj
	const render, active = 0, 1
	if err := enum.call(mEnumEndpoints, render, active, uintptr(unsafe.Pointer(&list))); err != nil {
		return nil, err
	}
	defer list.release()
	var n uint32
	if err := list.call(mCollectionCount, uintptr(unsafe.Pointer(&n))); err != nil {
		return nil, err
	}
	for i := range n {
		var dev *comObj
		if list.call(mCollectionItem, uintptr(i), uintptr(unsafe.Pointer(&dev))) != nil {
			continue
		}
		// The cable has a second end with 16 channels.
		if property(dev, &keyInterfaceName) == cableName && !strings.Contains(property(dev, &keyFriendlyName), "16") {
			return dev, nil
		}
		dev.release()
	}
	return nil, ErrNoCable
}

// Available reports whether the virtual sound card is installed.
func (m *Mic) Available() bool {
	return withEnumerator(func(enum *comObj) error {
		dev, err := cable(enum)
		dev.release()
		return err
	}) == nil
}

// MicPeak listens to what arrives in the virtual sound card and returns the highest sample (0..32767), for tests.
func MicPeak(ctx context.Context) (peak int, err error) {
	pick := func(enum *comObj) (*comObj, string, error) {
		dev, err := cable(enum)
		return dev, cableName, err
	}
	err = captureFrom(ctx, pick, func(string) {}, func(p []byte) error {
		for i := 0; i+1 < len(p); i += 2 {
			v := int(int16(p[i]) | int16(p[i+1])<<8)
			peak = max(peak, v, -v)
		}
		return nil
	})
	if ctx.Err() != nil {
		err = nil
	}
	return peak, err
}

func (s *micSession) play(ctx context.Context) error {
	return withEnumerator(func(enum *comObj) error {
		dev, err := cable(enum)
		if err != nil {
			return err
		}
		defer dev.release()
		var client, render *comObj
		if err := dev.call(mActivate, uintptr(unsafe.Pointer(&iidAudioClient)), 23, 0, uintptr(unsafe.Pointer(&client))); err != nil {
			return fmt.Errorf("IAudioClient: %w", err)
		}
		defer client.release()
		wf := waveFormat{tag: 1, channels: 1, rate: Rate, bytesPerSec: Rate * micFrame, align: micFrame, bits: 16}
		const autoConvert, goodSRC = 0x80000000, 0x08000000
		const buffer = 100 * 10000 // 100 ms in steps of 100 ns
		if err := client.call(mInitialize, 0, autoConvert|goodSRC, buffer, 0, uintptr(unsafe.Pointer(&wf)), 0); err != nil {
			return fmt.Errorf("open VB-CABLE: %w", err)
		}
		var size uint32
		if err := client.call(mBufferSize, uintptr(unsafe.Pointer(&size))); err != nil {
			return err
		}
		if err := client.call(mGetService, uintptr(unsafe.Pointer(&iidRenderClient)), uintptr(unsafe.Pointer(&render))); err != nil {
			return fmt.Errorf("IAudioRenderClient: %w", err)
		}
		defer render.release()
		if err := client.call(mStart); err != nil {
			return err
		}
		defer client.call(mStop)
		target := min(uint32(micBytes(micInDevice)/micFrame), size)
		tick := time.NewTicker(pollEvery)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-tick.C:
			}
			var queued uint32
			if err := client.call(mCurrentPadding, uintptr(unsafe.Pointer(&queued))); err != nil {
				return fmt.Errorf("VB-CABLE: %w", err)
			}
			if queued >= target {
				continue
			}
			s.mu.Lock()
			p := s.buf.take(int(target-queued) * micFrame)
			s.mu.Unlock()
			if len(p) == 0 {
				continue
			}
			var data *byte
			frames := uintptr(len(p) / micFrame)
			if err := render.call(mGetBuffer, frames, uintptr(unsafe.Pointer(&data))); err != nil {
				return fmt.Errorf("VB-CABLE: %w", err)
			}
			copy(unsafe.Slice(data, len(p)), p)
			if err := render.call(mReleaseBuffer, frames, 0); err != nil {
				return fmt.Errorf("VB-CABLE: %w", err)
			}
		}
	})
}
