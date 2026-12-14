package input

import (
	"fmt"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"winstream/server/internal/display"
)

var (
	user32           = syscall.NewLazyDLL("user32.dll")
	procSendInput    = user32.NewProc("SendInput")
	procGetCursorPos = user32.NewProc("GetCursorPos")
)

const (
	inputMouse    = 0
	inputKeyboard = 1

	mouseMove       = 0x0001
	mouseLeftDown   = 0x0002
	mouseLeftUp     = 0x0004
	mouseRightDown  = 0x0008
	mouseRightUp    = 0x0010
	mouseMiddleDown = 0x0020
	mouseMiddleUp   = 0x0040
	mouseXDown      = 0x0080
	mouseXUp        = 0x0100
	mouseWheel      = 0x0800
	mouseHWheel     = 0x1000
	mouseVirtual    = 0x4000
	mouseAbsolute   = 0x8000

	keyExtended = 0x0001
	keyUp       = 0x0002
	keyUnicode  = 0x0004
	keyScancode = 0x0008
)

// Layout of INPUT on amd64: type (4) + padding (4) + union (32) = 40 bytes.
type mouseInput struct {
	Type      uint32
	_         uint32
	Dx, Dy    int32
	MouseData uint32
	Flags     uint32
	Time      uint32
	Extra     uintptr
}

type keyInput struct {
	Type  uint32
	_     uint32
	VK    uint16
	Scan  uint16
	Flags uint32
	Time  uint32
	Extra uintptr
	_     [8]byte
}

func sendInput(p unsafe.Pointer, size uintptr) error {
	n, _, err := procSendInput.Call(1, uintptr(p), size)
	if n != 1 {
		return fmt.Errorf("SendInput: %v", err)
	}
	return nil
}

func sendMouse(dx, dy int32, data, flags uint32) error {
	in := mouseInput{Type: inputMouse, Dx: dx, Dy: dy, MouseData: data, Flags: flags}
	return sendInput(unsafe.Pointer(&in), unsafe.Sizeof(in))
}

// Windows is the real injector using SendInput.
type Windows struct{}

func (Windows) MoveAbs(x, y int32) error {
	v := display.VirtualScreen()
	nx := int32((int64(x-v.Left)*65535 + int64(v.W()-1)/2) / int64(max(v.W()-1, 1)))
	ny := int32((int64(y-v.Top)*65535 + int64(v.H()-1)/2) / int64(max(v.H()-1, 1)))
	return sendMouse(nx, ny, 0, mouseMove|mouseAbsolute|mouseVirtual)
}

func (Windows) CursorPos() (int32, int32) {
	var p struct{ X, Y int32 }
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	return p.X, p.Y
}

func (Windows) Button(b int, down bool) error {
	var flags, data uint32
	switch b {
	case 0:
		flags = pick(down, mouseLeftDown, mouseLeftUp)
	case 1:
		flags = pick(down, mouseMiddleDown, mouseMiddleUp)
	case 2:
		flags = pick(down, mouseRightDown, mouseRightUp)
	case 3, 4: // back / forward
		flags = pick(down, mouseXDown, mouseXUp)
		data = uint32(b - 2) // XBUTTON1 = 1, XBUTTON2 = 2
	default:
		return fmt.Errorf("unknown mouse button %d", b)
	}
	return sendMouse(0, 0, data, flags)
}

func (Windows) Wheel(dx, dy int32) error {
	if dy != 0 {
		if err := sendMouse(0, 0, uint32(dy), mouseWheel); err != nil {
			return err
		}
	}
	if dx != 0 {
		return sendMouse(0, 0, uint32(dx), mouseHWheel)
	}
	return nil
}

func (Windows) Key(k Key, down bool) error {
	in := keyInput{Type: inputKeyboard}
	if k.VK != 0 {
		in.VK = k.VK
	} else {
		in.Scan = k.Scan
		in.Flags = keyScancode
		if k.Extended {
			in.Flags |= keyExtended
		}
	}
	if !down {
		in.Flags |= keyUp
	}
	return sendInput(unsafe.Pointer(&in), unsafe.Sizeof(in))
}

func pick(c bool, a, b uint32) uint32 {
	if c {
		return a
	}
	return b
}

// Text types s as Unicode characters (KEYEVENTF_UNICODE), independent of the keyboard layout.
// Line breaks become Enter and tabs become Tab, because many programs ignore Unicode control characters.
func (w Windows) Text(s string) error {
	for _, r := range s {
		switch r {
		case '\n':
			if err := w.tap(Key{Scan: 0x1C}); err != nil {
				return err
			}
			continue
		case '\r':
			continue
		case '\t':
			if err := w.tap(Key{Scan: 0x0F}); err != nil {
				return err
			}
			continue
		}
		for _, u := range utf16.Encode([]rune{r}) {
			for _, up := range []bool{false, true} {
				in := keyInput{Type: inputKeyboard, Scan: u, Flags: keyUnicode}
				if up {
					in.Flags |= keyUp
				}
				if err := sendInput(unsafe.Pointer(&in), unsafe.Sizeof(in)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (w Windows) tap(k Key) error {
	if err := w.Key(k, true); err != nil {
		return err
	}
	return w.Key(k, false)
}

var procLockWorkStation = user32.NewProc("LockWorkStation")

// LockWorkStation locks Windows like Win+L. Windows ignores Win+L sent with SendInput.
func LockWorkStation() error {
	if r, _, err := procLockWorkStation.Call(); r == 0 {
		return fmt.Errorf("LockWorkStation: %w", err)
	}
	return nil
}
