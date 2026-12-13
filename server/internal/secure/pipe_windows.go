// Package secure shows and operates the secure desktop (UAC dialogs, lock screen) that winstream itself cannot reach.
//
// A scheduled task starts "winstream -secure" as SYSTEM at boot (the broker, session 0). It keeps one agent running
// in the session at the console, as SYSTEM on the desktop winsta0\Winlogon. The agent offers a named pipe that only
// administrators can open. While the secure desktop is active, winstream starts FFmpeg through it and sends its
// mouse and keyboard input there.
package secure

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// PipeName is the pipe of the agent.
const PipeName = `\\.\pipe\winstream-secure`

// Only SYSTEM and administrators (high integrity) may open the pipe. Its owner is SYSTEM, which only SYSTEM can set:
// that is how winstream recognizes the real agent.
const pipeSDDL = "O:SYD:P(A;;GA;;;SY)(A;;GA;;;BA)S:(ML;;NW;;;HI)"

var (
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	advapi32 = syscall.NewLazyDLL("advapi32.dll")

	procCreateNamedPipe       = kernel32.NewProc("CreateNamedPipeW")
	procConnectNamedPipe      = kernel32.NewProc("ConnectNamedPipe")
	procPipeClientPID         = kernel32.NewProc("GetNamedPipeClientProcessId")
	procPipeServerPID         = kernel32.NewProc("GetNamedPipeServerProcessId")
	procPipeServerSession     = kernel32.NewProc("GetNamedPipeServerSessionId")
	procPipeClientSession     = kernel32.NewProc("GetNamedPipeClientSessionId")
	procCancelIoEx            = kernel32.NewProc("CancelIoEx")
	procQueryImageName        = kernel32.NewProc("QueryFullProcessImageNameW")
	procProcessIdToSessionId  = kernel32.NewProc("ProcessIdToSessionId")
	procConsoleSession        = kernel32.NewProc("WTSGetActiveConsoleSessionId")
	procConvertSD             = advapi32.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	procConvertSidToStringSid = advapi32.NewProc("ConvertSidToStringSidW")
	procGetSecurityInfo       = advapi32.NewProc("GetSecurityInfo")
)

const (
	errorPipeConnected     = syscall.Errno(535)
	pipeAccessDuplex       = 0x3
	firstPipeInstance      = 0x00080000
	pipeRejectRemote       = 0x8
	pipeUnlimitedInstances = 255
	securitySQOSPresent    = 0x00100000
	securityIdentification = 0x00010000
	processQueryLimited    = 0x1000
)

// conn is one end of the pipe. Close also ends a read that is waiting.
type conn struct{ *os.File }

func (c conn) Close() error {
	procCancelIoEx.Call(c.Fd(), 0)
	return c.File.Close()
}

// listener creates pipe instances. The first one must not exist yet: nobody may have taken the name before.
type listener struct {
	sa    syscall.SecurityAttributes
	first bool
}

func newListener() (*listener, error) {
	var sd uintptr
	s, _ := syscall.UTF16PtrFromString(pipeSDDL)
	if r, _, err := procConvertSD.Call(uintptr(unsafe.Pointer(s)), 1, uintptr(unsafe.Pointer(&sd)), 0); r == 0 {
		return nil, fmt.Errorf("security descriptor: %w", err)
	}
	l := &listener{first: true}
	l.sa.Length = uint32(unsafe.Sizeof(l.sa))
	l.sa.SecurityDescriptor = sd
	return l, nil
}

// accept waits for the next client.
func (l *listener) accept() (conn, error) {
	name, _ := syscall.UTF16PtrFromString(PipeName)
	mode := uint32(pipeAccessDuplex)
	if l.first {
		mode |= firstPipeInstance
	}
	h, _, err := procCreateNamedPipe.Call(uintptr(unsafe.Pointer(name)), uintptr(mode), pipeRejectRemote,
		pipeUnlimitedInstances, 64<<10, 64<<10, 0, uintptr(unsafe.Pointer(&l.sa)))
	if syscall.Handle(h) == syscall.InvalidHandle {
		return conn{}, fmt.Errorf("CreateNamedPipe: %w", err)
	}
	l.first = false
	if r, _, err := procConnectNamedPipe.Call(h, 0); r == 0 && !errors.Is(err, errorPipeConnected) {
		syscall.CloseHandle(syscall.Handle(h))
		return conn{}, fmt.Errorf("ConnectNamedPipe: %w", err)
	}
	return conn{os.NewFile(h, "pipe")}, nil
}

// dial connects to the agent and checks that it really is SYSTEM in this session: otherwise any program could
// pretend to be the agent and read what is typed into a UAC dialog.
func dial() (conn, error) {
	name, _ := syscall.UTF16PtrFromString(PipeName)
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING,
		securitySQOSPresent|securityIdentification, 0)
	if err != nil {
		return conn{}, err
	}
	c := conn{os.NewFile(uintptr(h), "pipe")}
	var pid uint32
	if r, _, err := procPipeServerPID.Call(uintptr(h), uintptr(unsafe.Pointer(&pid))); r == 0 {
		c.Close()
		return conn{}, fmt.Errorf("GetNamedPipeServerProcessId: %w", err)
	}
	if owner, err := pipeOwner(h); err != nil || owner != "S-1-5-18" {
		c.Close()
		return conn{}, fmt.Errorf("the pipe does not belong to SYSTEM (%s %v)", owner, err)
	}
	var sid uint32
	if r, _, err := procPipeServerSession.Call(uintptr(h), uintptr(unsafe.Pointer(&sid))); r == 0 || sid != sessionOf(uint32(os.Getpid())) {
		c.Close()
		return conn{}, fmt.Errorf("the agent runs in another session (%d %v)", sid, err)
	}
	return c, nil
}

// checkClient lets only winstream from the same folder in the same session in.
func checkClient(c conn) error {
	var pid uint32
	if r, _, err := procPipeClientPID.Call(c.Fd(), uintptr(unsafe.Pointer(&pid))); r == 0 {
		return fmt.Errorf("GetNamedPipeClientProcessId: %w", err)
	}
	var sid uint32
	if r, _, err := procPipeClientSession.Call(c.Fd(), uintptr(unsafe.Pointer(&sid))); r == 0 || sid != sessionOf(uint32(os.Getpid())) {
		return fmt.Errorf("client %d is in another session (%d %v)", pid, sid, err)
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	img, err := imagePath(pid)
	if err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Clean(img), filepath.Clean(self)) {
		return fmt.Errorf("client %s is not %s", img, self)
	}
	return nil
}

func sessionOf(pid uint32) uint32 {
	var s uint32 = 0xFFFFFFFF
	procProcessIdToSessionId.Call(uintptr(pid), uintptr(unsafe.Pointer(&s)))
	return s
}

func consoleSession() uint32 {
	r, _, _ := procConsoleSession.Call()
	return uint32(r)
}

func imagePath(pid uint32) (string, error) {
	h, err := syscall.OpenProcess(processQueryLimited, false, pid)
	if err != nil {
		return "", err
	}
	defer syscall.CloseHandle(h)
	var buf [1024]uint16
	n := uint32(len(buf))
	if r, _, err := procQueryImageName.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); r == 0 {
		return "", err
	}
	return syscall.UTF16ToString(buf[:n]), nil
}

// pipeOwner returns the SID of the owner of the pipe.
func pipeOwner(h syscall.Handle) (string, error) {
	var owner, sd uintptr
	if r, _, _ := procGetSecurityInfo.Call(uintptr(h), 6, 1, uintptr(unsafe.Pointer(&owner)), 0, 0, 0, uintptr(unsafe.Pointer(&sd))); r != 0 { // SE_KERNEL_OBJECT, OWNER_SECURITY_INFORMATION
		return "", fmt.Errorf("GetSecurityInfo: %w", syscall.Errno(r))
	}
	defer syscall.LocalFree(syscall.Handle(sd))
	var s *uint16
	if r, _, err := procConvertSidToStringSid.Call(owner, uintptr(unsafe.Pointer(&s))); r == 0 {
		return "", err
	}
	defer syscall.LocalFree(syscall.Handle(unsafe.Pointer(s)))
	return syscall.UTF16ToString(unsafe.Slice(s, 256)), nil
}
