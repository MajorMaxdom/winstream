// Package supervise startet den Server als Kindprozess, beobachtet ihn über /healthz und startet ihn nach einem
// Absturz oder Hänger neu. Server und FFmpeg laufen in einem Job-Objekt: Endet der Aufpasser, enden auch sie.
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
	maxFails     = 3                // so viele Prüfungen hintereinander müssen scheitern
	streamPause  = 10 * time.Minute // Neustarts wegen fehlender Bilder höchstens so oft (hilft einer nicht, hilft auch der nächste kaum)
	minDelay     = time.Second
	maxDelay     = time.Minute
	stableUptime = time.Minute
)

// judge entscheidet anhand der Prüfungen, ob der Server neu gestartet werden muss.
type judge struct {
	fails      int
	last       string
	lastStream time.Time
}

// add nimmt das Ergebnis einer Prüfung ("" = keine Antwort) und liefert den Grund für einen Neustart oder "".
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
		return "keine Antwort"
	}
	j.lastStream = now
	return "keine Bilder"
}

// nextDelay ist die Wartezeit vor dem nächsten Start. Sie wächst nur, wenn der Server immer wieder gleich endet.
func nextDelay(prev, uptime time.Duration) time.Duration {
	if prev == 0 || uptime >= stableUptime {
		return minDelay
	}
	return min(prev*2, maxDelay)
}

// Run läuft, bis ctx endet. target liefert vor jedem Start die Adresse und ob TLS gilt (aus der Konfiguration).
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
		delay = nextDelay(delay, time.Since(start))
		log.Error("winstream wird neu gestartet", "grund", why, "lief", time.Since(start).Round(time.Second), "in", delay)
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
	defer syscall.CloseHandle(job) // beendet den Server samt FFmpeg
	cmd := exec.Command(exe, args...)
	cmd.Env = append(os.Environ(), Env+"=1")
	if err := cmd.Start(); err != nil {
		return err.Error()
	}
	if err := assign(job, cmd.Process.Pid); err != nil {
		log.Warn("Job-Objekt", "err", err)
	}
	log.Info("Aufpasser: winstream gestartet", "pid", cmd.Process.Pid)
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	var probe func() string
	if listen, useTLS, err := target(); err == nil { // sonst beendet sich der Server mit der Fehlermeldung selbst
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
			return fmt.Sprintf("beendet (%v)", err)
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

// prober fragt /healthz auf diesem Rechner ab und liefert den gemeldeten Zustand, "" ohne brauchbare Antwort.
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
	// Das Zertifikat gehört dem eigenen Server auf diesem Rechner und ist meist selbstsigniert. Ohne Keep-Alive prüft
	// jede Abfrage auch, ob er neue Verbindungen annimmt.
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

// JOBOBJECT_EXTENDED_LIMIT_INFORMATION; gebraucht wird nur LimitFlags.
type jobLimits struct {
	_          [2]int64
	LimitFlags uint32
	_          [124]byte
}

func newJob() (syscall.Handle, error) {
	h, _, err := procCreateJob.Call(0, 0)
	if h == 0 {
		return 0, fmt.Errorf("Job-Objekt anlegen: %w", err)
	}
	lim := jobLimits{LimitFlags: 0x2000} // JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if r, _, err := procSetJobInfo.Call(h, 9, uintptr(unsafe.Pointer(&lim)), unsafe.Sizeof(lim)); r == 0 {
		syscall.CloseHandle(syscall.Handle(h))
		return 0, fmt.Errorf("Job-Objekt einstellen: %w", err)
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
