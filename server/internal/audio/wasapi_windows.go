// Package audio captures the sound of Windows (WASAPI loopback) and encodes it as Opus with FFmpeg.
package audio

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

const (
	Rate       = 48000
	Channels   = 2
	frameBytes = 2 * Channels // s16le
)

// ErrNoDevice: Windows has no playback device at the moment.
var ErrNoDevice = errors.New("no playback device")

var (
	ole32            = syscall.NewLazyDLL("ole32.dll")
	procCoInit       = ole32.NewProc("CoInitializeEx")
	procCoUninit     = ole32.NewProc("CoUninitialize")
	procCoCreate     = ole32.NewProc("CoCreateInstance")
	procCoTaskFree   = ole32.NewProc("CoTaskMemFree")
	clsidEnumerator  = syscall.GUID{Data1: 0xBCDE0395, Data2: 0xE52F, Data3: 0x467C, Data4: [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}}
	iidEnumerator    = syscall.GUID{Data1: 0xA95664D2, Data2: 0x9614, Data3: 0x4F35, Data4: [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}}
	iidAudioClient   = syscall.GUID{Data1: 0x1CB9AD4C, Data2: 0xDBFA, Data3: 0x4C32, Data4: [8]byte{0xB1, 0x78, 0xC2, 0xF5, 0x68, 0xA7, 0x03, 0xB2}}
	iidCaptureClient = syscall.GUID{Data1: 0xC8ADBD64, Data2: 0xE71E, Data3: 0x48A0, Data4: [8]byte{0xA4, 0xDE, 0x18, 0x5C, 0x39, 0x5C, 0xD3, 0x17}}
)

// Slots in the COM method tables.
const (
	mRelease = 2
	// IMMDeviceEnumerator
	mGetDefaultEndpoint = 4
	// IMMDevice
	mActivate = 3
	mGetID    = 5
	// IAudioClient
	mInitialize = 3
	mStart      = 10
	mStop       = 11
	mGetService = 14
	// IAudioCaptureClient
	mGetBuffer     = 3
	mReleaseBuffer = 4
	mNextPacket    = 5
)

type comObj struct{ vtbl *[32]uintptr }

type hresult uint32

func (h hresult) Error() string { return fmt.Sprintf("HRESULT 0x%08X", uint32(h)) }

// call calls a COM method. The arguments contain addresses of Go variables; the directive keeps these on the heap, see
// comCall in package display.
//
//go:uintptrescapes
func (o *comObj) call(method int, args ...uintptr) error {
	r, _, _ := syscall.SyscallN(o.vtbl[method], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	if int32(r) < 0 {
		return hresult(r)
	}
	return nil
}

func (o *comObj) release() {
	if o != nil {
		_ = o.call(mRelease)
	}
}

type waveFormat struct {
	tag, channels     uint16
	rate, bytesPerSec uint32
	align, bits, size uint16
}

const (
	errNotFound = hresult(0x80070490)
	pollEvery   = 5 * time.Millisecond
	checkDevice = time.Second // how often to check whether the default device has changed
)

// capture records the default playback device until ctx ends or the device changes or disappears.
// onPCM gets 48 kHz, stereo, 16 bit. While nothing plays, no data arrives.
func capture(ctx context.Context, onOpen func(id string), onPCM func([]byte) error) error {
	return captureFrom(ctx, defaultDevice, onOpen, onPCM)
}

func captureFrom(ctx context.Context, pick func(*comObj) (*comObj, string, error), onOpen func(id string), onPCM func([]byte) error) error {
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
	dev, id, err := pick(enum)
	if err != nil {
		return err
	}
	defer dev.release()

	var client, capt *comObj
	if err := dev.call(mActivate, uintptr(unsafe.Pointer(&iidAudioClient)), 23, 0, uintptr(unsafe.Pointer(&client))); err != nil {
		return fmt.Errorf("IAudioClient: %w", err)
	}
	defer client.release()
	wf := waveFormat{tag: 1, channels: Channels, rate: Rate, bytesPerSec: Rate * frameBytes, align: frameBytes, bits: 16}
	const loopback, autoConvert, goodSRC = 0x20000, 0x80000000, 0x08000000
	const buffer = 200 * 10000 // 200 ms in steps of 100 ns
	if err := client.call(mInitialize, 0, loopback|autoConvert|goodSRC, buffer, 0, uintptr(unsafe.Pointer(&wf)), 0); err != nil {
		return fmt.Errorf("open loopback: %w", err)
	}
	if err := client.call(mGetService, uintptr(unsafe.Pointer(&iidCaptureClient)), uintptr(unsafe.Pointer(&capt))); err != nil {
		return fmt.Errorf("IAudioCaptureClient: %w", err)
	}
	defer capt.release()
	if err := client.call(mStart); err != nil {
		return fmt.Errorf("start capture: %w", err)
	}
	defer client.call(mStop)
	onOpen(id)

	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	checked := time.Now()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
		if err := drain(capt, onPCM); err != nil {
			return err
		}
		if time.Since(checked) > checkDevice {
			checked = time.Now()
			d, cur, err := pick(enum)
			d.release()
			if err != nil {
				return err
			}
			if cur != id {
				return nil // device changed: open again
			}
		}
	}
}

func drain(capt *comObj, onPCM func([]byte) error) error {
	for {
		var n uint32
		if err := capt.call(mNextPacket, uintptr(unsafe.Pointer(&n))); err != nil {
			return fmt.Errorf("capture: %w", err)
		}
		if n == 0 {
			return nil
		}
		var data *byte
		var frames, flags uint32
		if err := capt.call(mGetBuffer, uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&frames)), uintptr(unsafe.Pointer(&flags)), 0, 0); err != nil {
			return fmt.Errorf("capture: %w", err)
		}
		pcm := make([]byte, int(frames)*frameBytes)
		const silent = 2
		if flags&silent == 0 && data != nil && frames > 0 {
			copy(pcm, unsafe.Slice(data, len(pcm)))
		}
		if err := capt.call(mReleaseBuffer, uintptr(frames)); err != nil {
			return fmt.Errorf("capture: %w", err)
		}
		if err := onPCM(pcm); err != nil {
			return err
		}
	}
}

func defaultDevice(enum *comObj) (*comObj, string, error) {
	var dev *comObj
	if err := enum.call(mGetDefaultEndpoint, 0, 0, uintptr(unsafe.Pointer(&dev))); err != nil {
		if errors.Is(err, errNotFound) {
			return nil, "", ErrNoDevice
		}
		return nil, "", fmt.Errorf("default device: %w", err)
	}
	var id *uint16
	if err := dev.call(mGetID, uintptr(unsafe.Pointer(&id))); err != nil {
		dev.release()
		return nil, "", fmt.Errorf("device ID: %w", err)
	}
	defer procCoTaskFree.Call(uintptr(unsafe.Pointer(id)))
	var s []uint16
	for p := unsafe.Pointer(id); *(*uint16)(p) != 0; p = unsafe.Add(p, 2) {
		s = append(s, *(*uint16)(p))
	}
	return dev, syscall.UTF16ToString(s), nil
}
