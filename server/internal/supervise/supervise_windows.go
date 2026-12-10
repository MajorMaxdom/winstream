// Package supervise starts the server as a child process, watches it through /healthz and restarts it after a
// crash or hang. Server and FFmpeg run in a job object: when the supervisor ends, they end too.
package supervise

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	"winstream/server/internal/health"
)

// Env is set for the server, so it knows that somebody restarts it after it exits.
const Env = "WINSTREAM_SUPERVISED"

const (
	pollEvery    = 10 * time.Second
	pollTimeout  = 5 * time.Second
	maxFails     = 3                // this many checks in a row have to fail
	streamPause  = 10 * time.Minute // restarts because of missing pictures at most this often (if one does not help, the next one hardly will)
	minDelay     = time.Second
	maxDelay     = time.Minute
	stableUptime = time.Minute
)

// cleanExit is the reason if winstream ended without an error.
const cleanExit = "ended by itself"

// judge decides from the checks whether the server has to be restarted.
type judge struct {
	fails      int
	last       string
	lastStream time.Time
}

// add takes the result of a check ("" = no answer) and returns the reason for a restart or "".
func (j *judge) add(now time.Time, status string) string {
	bad := status == "" || status == health.Stream && now.Sub(j.lastStream) >= streamPause
	if !bad || status != j.last {
		j.fails = 0
	}
	j.last = status
	if !bad {
		return ""
	}
	if j.fails++; j.fails < maxFails {
		return ""
	}
	j.fails = 0
	if status == "" {
		return "no answer"
	}
	j.lastStream = now
	return "no pictures"
}

// nextDelay is the waiting time before the next start. It only grows if the server keeps ending right away.
func nextDelay(prev, uptime time.Duration) time.Duration {
	if prev == 0 || uptime >= stableUptime {
		return minDelay
	}
	return min(prev*2, maxDelay)
}

// Run runs until ctx ends. Before every start target returns the address and whether TLS applies (from the configuration).
func Run(ctx context.Context, log *slog.Logger, args []string, target func() (listen string, tls bool, err error)) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	var delay time.Duration
	j := &judge{}
	for ctx.Err() == nil {
		start := time.Now()
		why := runOnce(ctx, log, exe, args, j, target)
		if ctx.Err() != nil {
			break
		}
		if why == cleanExit && time.Since(start) > maxDelay/6 { // somebody asked for a restart
			log.Info("winstream ended, starting it again")
			continue
		}
		delay = nextDelay(delay, time.Since(start))
		log.Error("restarting winstream", "reason", why, "ran", time.Since(start).Round(time.Second), "in", delay)
		select {
		case <-ctx.Done():
		case <-time.After(delay):
		}
	}
	return nil
}

func runOnce(ctx context.Context, log *slog.Logger, exe string, args []string, j *judge, target func() (string, bool, error)) string {
	job, err := newJob()
	if err != nil {
		return err.Error()
	}
	defer syscall.CloseHandle(job) // ends the server including FFmpeg
	cmd := exec.Command(exe, args...)
	cmd.Env = append(os.Environ(), Env+"=1")
	if err := cmd.Start(); err != nil {
		return err.Error()
	}
	if err := assign(job, cmd.Process.Pid); err != nil {
		log.Warn("job object", "err", err)
	}
	log.Info("supervisor: winstream started", "pid", cmd.Process.Pid)
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	var probe func() string
	if listen, useTLS, err := target(); err == nil { // otherwise the server ends by itself with the error message
		probe = prober(listen, useTLS)
	}
	j.fails, j.last = 0, ""
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = cmd.Process.Kill()
			return ""
		case err := <-exited:
			if err == nil {
				return cleanExit
			}
			return fmt.Sprintf("ended (%v)", err)
		case <-t.C:
			if probe == nil {
				continue
			}
			if why := j.add(time.Now(), probe()); why != "" {
				_ = cmd.Process.Kill()
				<-exited
				return why
			}
		}
	}
}

// prober queries /healthz on this computer and returns the reported state, "" without a usable answer.
func prober(listen string, useTLS bool) func() string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return nil
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	scheme := "http"
	if useTLS {
		scheme = "https"
	}
	url := scheme + "://" + net.JoinHostPort(host, port) + "/healthz"
	// The certificate belongs to our own server on this computer and is usually self-signed. Without keep-alive
	// every query also checks whether the server accepts new connections.
	c := &http.Client{Timeout: pollTimeout, Transport: &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	return func() string {
		res, err := c.Get(url)
		if err != nil {
			return ""
		}
		defer res.Body.Close()
		var r health.Report
		if json.NewDecoder(res.Body).Decode(&r) != nil {
			return ""
		}
		return r.Status
	}
}

var (
	kernel32          = syscall.NewLazyDLL("kernel32.dll")
	procCreateJob     = kernel32.NewProc("CreateJobObjectW")
	procSetJobInfo    = kernel32.NewProc("SetInformationJobObject")
	procAssignProcess = kernel32.NewProc("AssignProcessToJobObject")
)

// JOBOBJECT_EXTENDED_LIMIT_INFORMATION; only LimitFlags is needed.
type jobLimits struct {
	_          [2]int64
	LimitFlags uint32
	_          [124]byte
}

func newJob() (syscall.Handle, error) {
	h, _, err := procCreateJob.Call(0, 0)
	if h == 0 {
		return 0, fmt.Errorf("create job object: %w", err)
	}
	lim := jobLimits{LimitFlags: 0x2000} // JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if r, _, err := procSetJobInfo.Call(h, 9, uintptr(unsafe.Pointer(&lim)), unsafe.Sizeof(lim)); r == 0 {
		syscall.CloseHandle(syscall.Handle(h))
		return 0, fmt.Errorf("configure job object: %w", err)
	}
	return syscall.Handle(h), nil
}

func assign(job syscall.Handle, pid int) error {
	p, err := syscall.OpenProcess(0x0101, false, uint32(pid)) // PROCESS_SET_QUOTA | PROCESS_TERMINATE
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(p)
	if r, _, err := procAssignProcess.Call(uintptr(job), uintptr(p)); r == 0 {
		return err
	}
	return nil
}
