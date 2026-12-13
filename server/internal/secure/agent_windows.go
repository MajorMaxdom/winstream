package secure

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"winstream/server/internal/input"
)

var (
	user32               = syscall.NewLazyDLL("user32.dll")
	procOpenInputDesktop = user32.NewProc("OpenInputDesktop")
	procSetThreadDesktop = user32.NewProc("SetThreadDesktop")
	procCloseDesktop     = user32.NewProc("CloseDesktop")
	procGetCursorPos     = user32.NewProc("GetCursorPos")
	procPhysicalPos      = user32.NewProc("GetPhysicalCursorPos")
	procDuplicateTokenEx = advapi32.NewProc("DuplicateTokenEx")
	procSetTokenInfo     = advapi32.NewProc("SetTokenInformation")
	procCreateAsUser     = advapi32.NewProc("CreateProcessAsUserW")
	procCreateJob        = kernel32.NewProc("CreateJobObjectW")
	procSetJobInfo       = kernel32.NewProc("SetInformationJobObject")
	procAssignToJob      = kernel32.NewProc("AssignProcessToJobObject")
	procGetExitCode      = kernel32.NewProc("GetExitCodeProcess")
	procTerminateProcess = kernel32.NewProc("TerminateProcess")
	procResumeThread     = kernel32.NewProc("ResumeThread")
)

// request is the first line a client sends.
type request struct {
	Op   string   `json:"op"` // "capture" or "input"
	Exe  string   `json:"exe,omitempty"`
	Args []string `json:"args,omitempty"`
}

// call is one input action, reply its answer.
type call struct {
	F    string    `json:"f"` // move, pos, button, wheel, key, text
	X    int32     `json:"x,omitempty"`
	Y    int32     `json:"y,omitempty"`
	B    int       `json:"b,omitempty"`
	Down bool      `json:"down,omitempty"`
	Key  input.Key `json:"key"`
	Text string    `json:"text,omitempty"`
}

type reply struct {
	X   int32  `json:"x,omitempty"`
	Y   int32  `json:"y,omitempty"`
	Err string `json:"err,omitempty"`
}

// RunAgent serves winstream in this session until the process is ended. It runs as SYSTEM on winsta0\Winlogon.
func RunAgent(log *slog.Logger) error {
	l, err := newListener()
	if err != nil {
		return err
	}
	log.Info("secure desktop agent ready", "session", sessionOf(uint32(os.Getpid())))
	for {
		c, err := l.accept()
		if err != nil {
			return err
		}
		go func() {
			defer c.Close()
			if err := checkClient(c); err != nil {
				log.Warn("client refused", "err", err)
				return
			}
			if err := serve(log, c); err != nil {
				log.Warn("client", "err", err)
			}
		}()
	}
}

func serve(log *slog.Logger, c conn) error {
	r := bufio.NewReader(c)
	line, err := r.ReadBytes('\n')
	if err != nil {
		return nil // only checked whether the agent is there
	}
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		return err
	}
	switch req.Op {
	case "capture":
		return capture(log, c, req)
	case "input":
		return inject(r, c)
	}
	return fmt.Errorf("unknown request %q", req.Op)
}

// capture runs FFmpeg on the secure desktop. Its output goes straight into the pipe; when winstream closes the pipe,
// FFmpeg fails to write and ends, also when the normal desktop comes back (the capture is lost then).
func capture(log *slog.Logger, c conn, req request) error {
	cmd := exec.Command(req.Exe, req.Args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	cmd.Stdout = c.File
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	log.Info("capturing the secure desktop", "pid", cmd.Process.Pid)
	sc := bufio.NewScanner(stderr)
	for sc.Scan() {
		log.Info("ffmpeg", "msg", sc.Text())
	}
	err = cmd.Wait()
	log.Info("capture ended", "err", err)
	return nil
}

// inject executes input actions on the desktop that has the input right now.
func inject(r *bufio.Reader, c conn) error {
	runtime.LockOSThread() // SetThreadDesktop applies to this thread
	var desk uintptr
	defer func() {
		if desk != 0 {
			procCloseDesktop.Call(desk)
		}
	}()
	var inj input.Windows
	enc := json.NewEncoder(c)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return nil
		}
		var k call
		if err := json.Unmarshal(line, &k); err != nil {
			return err
		}
		var rep reply
		if h, _, err := procOpenInputDesktop.Call(0, 0, 0x10000000); h == 0 { // GENERIC_ALL
			rep.Err = fmt.Sprintf("OpenInputDesktop: %v", err)
		} else if r, _, err := procSetThreadDesktop.Call(h); r == 0 {
			procCloseDesktop.Call(h)
			rep.Err = fmt.Sprintf("SetThreadDesktop: %v", err)
		} else {
			if desk != 0 {
				procCloseDesktop.Call(desk)
			}
			desk = h
			if err := do(inj, k, &rep); err != nil {
				rep.Err = err.Error()
			}
		}
		if err := enc.Encode(rep); err != nil {
			return err
		}
	}
}

func do(inj input.Windows, k call, rep *reply) error {
	switch k.F {
	case "move":
		return inj.MoveAbs(k.X, k.Y)
	case "pos":
		var err error
		rep.X, rep.Y, err = cursorPos()
		return err
	case "button":
		return inj.Button(k.B, k.Down)
	case "wheel":
		return inj.Wheel(k.X, k.Y)
	case "key":
		return inj.Key(k.Key, k.Down)
	case "text":
		return inj.Text(k.Text)
	}
	return fmt.Errorf("unknown action %q", k.F)
}

// RunBroker runs as SYSTEM in session 0 (scheduled task) and keeps an agent running in the session at the console.
// The agent is in a job object: when the broker ends, the agent ends too.
func RunBroker(ctx context.Context, log *slog.Logger, agentArgs []string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	job, _, err := procCreateJob.Call(0, 0)
	if job == 0 {
		return fmt.Errorf("CreateJobObject: %w", err)
	}
	var lim jobLimits
	lim.Basic.LimitFlags = 0x2000 // JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if r, _, err := procSetJobInfo.Call(job, 9, uintptr(unsafe.Pointer(&lim)), unsafe.Sizeof(lim)); r == 0 {
		return fmt.Errorf("SetInformationJobObject: %w", err)
	}
	log.Info("secure desktop broker started")
	var cur *agent
	var lastErr string
	stop := func() {
		if cur != nil {
			cur.kill()
			cur = nil
		}
	}
	defer stop()
	for {
		sid := consoleSession()
		if cur != nil && (cur.exited() || cur.session != sid) {
			log.Info("agent ends", "session", cur.session, "console", sid)
			stop()
		}
		if cur == nil && sid != 0xFFFFFFFF {
			a, err := startAgent(sid, self, agentArgs, job)
			if err != nil {
				if err.Error() != lastErr {
					log.Error("starting the agent", "session", sid, "err", err)
					lastErr = err.Error()
				}
			} else {
				log.Info("agent started", "session", sid, "pid", a.pid)
				cur, lastErr = a, ""
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Second):
		}
	}
}

type jobLimits struct {
	Basic struct {
		PerProcessUserTimeLimit int64
		PerJobUserTimeLimit     int64
		LimitFlags              uint32
		MinimumWorkingSetSize   uintptr
		MaximumWorkingSetSize   uintptr
		ActiveProcessLimit      uint32
		Affinity                uintptr
		PriorityClass           uint32
		SchedulingClass         uint32
	}
	IoInfo                [6]uint64
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

type agent struct {
	pid     uint32
	h       syscall.Handle
	session uint32
}

func (a *agent) exited() bool {
	var code uint32
	procGetExitCode.Call(uintptr(a.h), uintptr(unsafe.Pointer(&code)))
	return code != 259 // STILL_ACTIVE
}

func (a *agent) kill() {
	procTerminateProcess.Call(uintptr(a.h), 1)
	syscall.WaitForSingleObject(a.h, 5000)
	syscall.CloseHandle(a.h)
}

type startupInfo struct {
	cb                                       uint32
	_                                        *uint16
	desktop, title                           *uint16
	x, y, xSize, ySize, xChars, yChars, fill uint32
	flags                                    uint32
	show, _                                  uint16
	_                                        *byte
	stdin, stdout, stderr                    syscall.Handle
}

// startAgent starts this program with the broker's own SYSTEM token in session sid on the secure desktop.
func startAgent(sid uint32, exe string, args []string, job uintptr) (*agent, error) {
	p, _ := syscall.GetCurrentProcess()
	var t syscall.Token
	if err := syscall.OpenProcessToken(p, syscall.TOKEN_ALL_ACCESS, &t); err != nil {
		return nil, fmt.Errorf("OpenProcessToken: %w", err)
	}
	defer t.Close()
	var dup syscall.Handle
	if r, _, err := procDuplicateTokenEx.Call(uintptr(t), 0x02000000, 0, 2, 1, uintptr(unsafe.Pointer(&dup))); r == 0 { // MAXIMUM_ALLOWED, impersonation, primary
		return nil, fmt.Errorf("DuplicateTokenEx: %w", err)
	}
	defer syscall.CloseHandle(dup)
	if r, _, err := procSetTokenInfo.Call(uintptr(dup), 12, uintptr(unsafe.Pointer(&sid)), 4); r == 0 { // TokenSessionId
		return nil, fmt.Errorf("SetTokenInformation: %w", err)
	}
	line := syscall.EscapeArg(exe)
	for _, a := range args {
		line += " " + syscall.EscapeArg(a)
	}
	cmd, _ := syscall.UTF16PtrFromString(line)
	si := startupInfo{desktop: syscall.StringToUTF16Ptr(`winsta0\Winlogon`)}
	si.cb = uint32(unsafe.Sizeof(si))
	var pi syscall.ProcessInformation
	const flags = 0x08000000 | 0x4 // CREATE_NO_WINDOW | CREATE_SUSPENDED: into the job before it runs
	if r, _, err := procCreateAsUser.Call(uintptr(dup), 0, uintptr(unsafe.Pointer(cmd)), 0, 0, 0, flags, 0, 0,
		uintptr(unsafe.Pointer(&si)), uintptr(unsafe.Pointer(&pi))); r == 0 {
		return nil, fmt.Errorf("CreateProcessAsUser: %w", err)
	}
	defer syscall.CloseHandle(pi.Thread)
	if r, _, err := procAssignToJob.Call(job, uintptr(pi.Process)); r == 0 {
		procTerminateProcess.Call(uintptr(pi.Process), 1)
		syscall.CloseHandle(pi.Process)
		return nil, fmt.Errorf("AssignProcessToJobObject: %w", err)
	}
	procResumeThread.Call(uintptr(pi.Thread))
	return &agent{pid: pi.ProcessId, h: pi.Process, session: sid}, nil
}

// errNoAgent: the scheduled task winstream-secure is not running.
var errNoAgent = errors.New("the secure desktop helper is not running (task winstream-secure)")

// cursorPos reads the pointer on the input desktop. Unlike input.Windows it reports a failure instead of 0,0.
func cursorPos() (int32, int32, error) {
	var p struct{ X, Y int32 }
	if r, _, err := procGetCursorPos.Call(uintptr(unsafe.Pointer(&p))); r != 0 {
		return p.X, p.Y, nil
	} else if r, _, err2 := procPhysicalPos.Call(uintptr(unsafe.Pointer(&p))); r != 0 {
		return p.X, p.Y, nil
	} else {
		return 0, 0, fmt.Errorf("GetCursorPos: %v, GetPhysicalCursorPos: %v", err, err2)
	}
}
