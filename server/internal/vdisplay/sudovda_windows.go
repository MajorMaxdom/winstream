// Package vdisplay steuert den virtuellen Anzeigetreiber SudoVDA (IddCx): virtuelle Monitore mit beliebiger
// Auflösung zur Laufzeit anlegen und entfernen und die Render-GPU festlegen.
// Schnittstelle nach sudovda-ioctl.h (Protokoll 0.2.x), wie sie Apollo verwendet.
package vdisplay

import (
	"crypto/rand"
	"errors"
	"fmt"
	"syscall"
	"unsafe"
)

// GUID der Geräteschnittstelle von SudoVDA: {e5bcc234-1e0c-418a-a0d4-ef8b7501414d}
var interfaceGUID = guid{0xe5bcc234, 0x1e0c, 0x418a, [8]byte{0xa0, 0xd4, 0xef, 0x8b, 0x75, 0x01, 0x41, 0x4d}}

type guid struct {
	Data1        uint32
	Data2, Data3 uint16
	Data4        [8]byte
}

// CTL_CODE(FILE_DEVICE_UNKNOWN, fn, METHOD_BUFFERED, FILE_ANY_ACCESS)
func ctl(fn uint32) uint32 { return 0x22<<16 | fn<<2 }

var (
	ioctlAdd        = ctl(0x800)
	ioctlRemove     = ctl(0x801)
	ioctlSetAdapter = ctl(0x802)
	ioctlWatchdog   = ctl(0x803)
	ioctlPing       = ctl(0x888)
	ioctlVersion    = ctl(0x8FF)
)

type addParams struct {
	Width, Height, Refresh uint32
	Monitor                guid
	DeviceName             [14]byte
	SerialNumber           [14]byte
}

type addOut struct {
	LUIDLow  uint32
	LUIDHigh int32
	TargetID uint32
}

type Version struct {
	Major, Minor, Incremental uint8
	TestBuild                 bool
}

var (
	setupapi                     = syscall.NewLazyDLL("setupapi.dll")
	procGetClassDevs             = setupapi.NewProc("SetupDiGetClassDevsW")
	procEnumDeviceInterfaces     = setupapi.NewProc("SetupDiEnumDeviceInterfaces")
	procGetDeviceInterfaceDetail = setupapi.NewProc("SetupDiGetDeviceInterfaceDetailW")
	procDestroyDeviceInfoList    = setupapi.NewProc("SetupDiDestroyDeviceInfoList")
	errNotInstalled              = errors.New("SudoVDA nicht installiert (keine Geräteschnittstelle gefunden)")
)

// Device ist eine geöffnete Verbindung zum Treiber.
type Device struct{ h syscall.Handle }

// Open öffnet die erste SudoVDA-Geräteschnittstelle.
func Open() (*Device, error) {
	const digcfPresent, digcfDeviceInterface = 0x2, 0x10
	hdev, _, err := procGetClassDevs.Call(uintptr(unsafe.Pointer(&interfaceGUID)), 0, 0, digcfPresent|digcfDeviceInterface)
	if hdev == uintptr(syscall.InvalidHandle) {
		return nil, fmt.Errorf("SetupDiGetClassDevs: %v", err)
	}
	defer procDestroyDeviceInfoList.Call(hdev)

	type ifData struct {
		Size     uint32
		Class    guid
		Flags    uint32
		Reserved uintptr
	}
	d := ifData{Size: uint32(unsafe.Sizeof(ifData{}))}
	if r, _, _ := procEnumDeviceInterfaces.Call(hdev, 0, uintptr(unsafe.Pointer(&interfaceGUID)), 0, uintptr(unsafe.Pointer(&d))); r == 0 {
		return nil, errNotInstalled
	}
	var need uint32
	procGetDeviceInterfaceDetail.Call(hdev, uintptr(unsafe.Pointer(&d)), 0, 0, uintptr(unsafe.Pointer(&need)), 0)
	if need < 8 {
		return nil, errors.New("SetupDiGetDeviceInterfaceDetail: Größe unbekannt")
	}
	buf := make([]uint16, (need+1)/2+1)
	*(*uint32)(unsafe.Pointer(&buf[0])) = 8 // cbSize von SP_DEVICE_INTERFACE_DETAIL_DATA_W auf amd64
	if r, _, err := procGetDeviceInterfaceDetail.Call(hdev, uintptr(unsafe.Pointer(&d)), uintptr(unsafe.Pointer(&buf[0])), uintptr(need), 0, 0); r == 0 {
		return nil, fmt.Errorf("SetupDiGetDeviceInterfaceDetail: %v", err)
	}
	path := syscall.UTF16ToString(buf[2:]) // DevicePath beginnt nach dem 4-Byte-cbSize
	p, _ := syscall.UTF16PtrFromString(path)
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, fmt.Errorf("CreateFile(%s): %w", path, err)
	}
	return &Device{h: h}, nil
}

func (d *Device) Close() error { return syscall.CloseHandle(d.h) }

func (d *Device) ioctl(code uint32, in unsafe.Pointer, inLen uint32, out unsafe.Pointer, outLen uint32) error {
	var n uint32
	return syscall.DeviceIoControl(d.h, code, (*byte)(in), inLen, (*byte)(out), outLen, &n, nil)
}

func (d *Device) Version() (Version, error) {
	var v Version
	err := d.ioctl(ioctlVersion, nil, 0, unsafe.Pointer(&v), uint32(unsafe.Sizeof(v)))
	return v, err
}

// Watchdog liefert Timeout und Restzeit in Sekunden. Ohne Ping innerhalb des Timeouts entfernt der Treiber
// alle virtuellen Monitore (Schutz, falls das steuernde Programm abstürzt).
func (d *Device) Watchdog() (timeout, countdown uint32, err error) {
	var o struct{ Timeout, Countdown uint32 }
	err = d.ioctl(ioctlWatchdog, nil, 0, unsafe.Pointer(&o), uint32(unsafe.Sizeof(o)))
	return o.Timeout, o.Countdown, err
}

func (d *Device) Ping() error { return d.ioctl(ioctlPing, nil, 0, nil, 0) }

// SetRenderAdapter legt die GPU fest, auf der die virtuellen Monitore gerendert werden.
func (d *Device) SetRenderAdapter(luidLow uint32, luidHigh int32) error {
	in := struct {
		Low  uint32
		High int32
	}{luidLow, luidHigh}
	return d.ioctl(ioctlSetAdapter, unsafe.Pointer(&in), uint32(unsafe.Sizeof(in)), nil, 0)
}

// Monitor ist ein angelegter virtueller Monitor.
type Monitor struct {
	ID       guid
	TargetID uint32
	LUIDLow  uint32
	LUIDHigh int32
}

// Add legt einen virtuellen Monitor an. name und serial werden auf 13 Zeichen gekürzt.
func (d *Device) Add(width, height, refresh uint32, name, serial string) (Monitor, error) {
	var id guid
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return Monitor{}, err
	}
	copy((*[16]byte)(unsafe.Pointer(&id))[:], b)
	p := addParams{Width: width, Height: height, Refresh: refresh, Monitor: id}
	copy(p.DeviceName[:13], name)
	copy(p.SerialNumber[:13], serial)
	var o addOut
	if err := d.ioctl(ioctlAdd, unsafe.Pointer(&p), uint32(unsafe.Sizeof(p)), unsafe.Pointer(&o), uint32(unsafe.Sizeof(o))); err != nil {
		return Monitor{}, fmt.Errorf("Monitor anlegen (%dx%d@%d): %w", width, height, refresh, err)
	}
	return Monitor{ID: id, TargetID: o.TargetID, LUIDLow: o.LUIDLow, LUIDHigh: o.LUIDHigh}, nil
}

func (d *Device) Remove(m Monitor) error {
	in := struct{ ID guid }{m.ID}
	return d.ioctl(ioctlRemove, unsafe.Pointer(&in), uint32(unsafe.Sizeof(in)), nil, 0)
}
