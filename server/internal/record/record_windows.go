// Package record saves a screen including sound to MP4 files. It uses its own capture and encoder, so quality and
// frame rate of the live stream do not affect the recording and the other way round.
package record

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"winstream/server/internal/audio"
)

const (
	maxLength  = 4 * time.Hour
	minFree    = 5 << 30 // bytes that must stay free on the disk
	maxFails   = 5
	stopWait   = 10 * time.Second
	stuckAfter = 15 * time.Second // FFmpeg has not read any sound for this long
)

// Screen holds a screen while it is being recorded, so a virtual monitor survives the last browser leaving.
type Screen struct {
	// Output returns the DXGI adapter and output at this moment; both change with the monitor layout.
	Output  func() (adapter, output int, err error)
	Release func()
}

type Recorder struct {
	Log    *slog.Logger
	FFmpeg string
	Dir    string
	Hold   func(screen int) (*Screen, error)
	// Changed is called after a recording has started or ended.
	Changed func()

	mu      sync.Mutex
	screen  int
	sound   bool
	started time.Time
	cancel  context.CancelFunc // != nil: recording
	done    chan struct{}
}

// State describes the running recording.
type State struct {
	Active  bool   `json:"active"`
	Screen  int    `json:"screen,omitempty"` // 1-based
	Seconds int    `json:"seconds"`          // since the start
	Sound   bool   `json:"sound"`
	Free    uint64 `json:"free_bytes"`
}

type File struct {
	Name string    `json:"name"`
	Size int64     `json:"size"`
	Time time.Time `json:"time"`
}

func (r *Recorder) State() State {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := State{Active: r.cancel != nil, Free: freeBytes(r.Dir)}
	if s.Active {
		s.Screen, s.Sound, s.Seconds = r.screen+1, r.sound, int(time.Since(r.started).Seconds())
	}
	return s
}

// Start records a screen, with or without the sound Windows plays.
func (r *Recorder) Start(screen int, sound bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancel != nil {
		return errors.New("a recording is already running")
	}
	if err := os.MkdirAll(r.Dir, 0o755); err != nil {
		return err
	}
	if freeBytes(r.Dir) < minFree {
		return errors.New("less than 5 GB free on the disk")
	}
	s, err := r.Hold(screen)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), maxLength)
	done := make(chan struct{})
	r.screen, r.sound, r.started, r.cancel, r.done = screen, sound, time.Now(), cancel, done
	go func() {
		defer close(done)
		r.run(ctx, s, sound)
		cancel()
		s.Release()
		r.mu.Lock()
		r.cancel = nil
		r.mu.Unlock()
		r.Changed()
	}()
	go r.Changed()
	return nil
}

// Stop ends the recording and waits until the file is complete.
func (r *Recorder) Stop() {
	r.mu.Lock()
	cancel, done := r.cancel, r.done
	r.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// run writes one file after the other: when the monitor changes its size, FFmpeg ends and the next part begins.
func (r *Recorder) run(ctx context.Context, s *Screen, sound bool) {
	var pcm *pcmQueue // nil = without sound
	if sound {
		pcm = &pcmQueue{limit: audio.Bytes(5 * time.Second)} // nobody is reading between two parts
		go audio.CapturePCM(ctx, func(b []byte) { pcm.add(b) })
	}
	fails := 0
	for ctx.Err() == nil {
		path := filepath.Join(r.Dir, "winstream-"+time.Now().Format("2006-01-02_15-04-05")+".mp4")
		start := time.Now()
		err := r.part(ctx, s, path, pcm)
		if ctx.Err() != nil {
			break
		}
		if time.Since(start) > 5*time.Second {
			fails = 0
		}
		if freeBytes(r.Dir) < minFree {
			r.Log.Warn("recording stopped, disk almost full")
			return
		}
		if fails++; fails >= maxFails {
			r.Log.Error("recording stopped", "err", err)
			return
		}
		r.Log.Info("recording continues in a new file", "reason", err)
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

// args: the sound begins at t0 (Unix time in seconds), the picture a moment later, once FFmpeg is ready. The filter puts the
// first frame at its real time, and the constant frame rate repeats it back to the start. So both stay in step.
func args(adapter, output int, t0 float64, path string) []string {
	pts := fmt.Sprintf(`if(eq(N\,0)\,st(0\,RTCTIME))*0+PTS-STARTPTS+(ld(0)/1000000-%.6f)/TB`, t0)
	args := append(head(adapter),
		// Without this, FFmpeg listens to the sound for 5 s before it starts to record.
		"-probesize", "32", "-analyzeduration", "0", "-fflags", "nobuffer", "-thread_queue_size", "1024", "-f", "wav", "-max_size", "7680", "-i", "pipe:0")
	args = append(append(args, picture(output, ",setpts='"+pts+"'")...), "-map", "0:a", "-fps_mode", "cfr", "-r", "30", "-c:a", "aac", "-b:a", "160k", "-shortest",
		// The default of 10 s would hold back the picture for the first 10 s of sound.
		"-shortest_buf_duration", "0.5")
	return append(args, path)
}

func silentArgs(adapter, output int, path string) []string {
	return append(append(head(adapter), picture(output, "")...), path)
}

func head(adapter int) []string {
	return []string{"-hide_banner", "-nostats", "-loglevel", "error", "-y",
		"-init_hw_device", "d3d11va=d3d:" + strconv.Itoa(adapter), "-filter_hw_device", "d3d"}
}

func picture(output int, filter string) []string {
	return []string{"-filter_complex", fmt.Sprintf("ddagrab=output_idx=%d:framerate=30:draw_mouse=1%s[v]", output, filter), "-map", "[v]",
		"-c:v", "h264_nvenc", "-preset", "p4", "-tune", "hq", "-rc", "vbr", "-cq", "24", "-b:v", "0", "-maxrate", "20M", "-bufsize", "40M",
		"-g", "60", "-profile:v", "high",
		// Fragmented: the file stays playable even if the machine crashes in the middle of a recording.
		"-movflags", "+frag_keyframe+empty_moov+default_base_moof"}
}

func (r *Recorder) part(ctx context.Context, s *Screen, path string, pcm *pcmQueue) error {
	a, o, err := s.Output()
	if err != nil {
		return err
	}
	start := time.Now()
	av := silentArgs(a, o, path)
	if pcm != nil {
		pcm.reset()
		av = args(a, o, float64(start.UnixMicro())/1e6, path)
	}
	cmd := exec.Command(r.FFmpeg, av...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	r.Log.Info("recording", "file", filepath.Base(path))
	last := make(chan string, 1)
	go func() {
		sc, l := bufio.NewScanner(stderr), ""
		for sc.Scan() {
			l = sc.Text()
		}
		last <- l
	}()
	exited := make(chan struct{})
	var waitErr error
	var msg string
	go func() { msg = <-last; waitErr = cmd.Wait(); close(exited) }()

	// FFmpeg reads the sound in bursts, so writing may block for more than half a second. It has its own goroutine,
	// otherwise the sound would be placed at the wrong time.
	out := &pcmQueue{limit: audio.Bytes(stuckAfter)}
	end := make(chan struct{})
	go func() {
		defer in.Close()
		if pcm == nil { // FFmpeg ends when it reads a "q"
			select {
			case <-end:
			case <-exited:
			}
			_, _ = in.Write([]byte("q"))
			return
		}
		_, err := in.Write(audio.WAVHeader())
		for err == nil {
			if b := out.take(); len(b) > 0 {
				_, err = in.Write(b)
				continue
			}
			select {
			case <-end:
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()
	sound := aligner{}
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	checked := start
	var kill *time.Timer
	finish := func() { // with sound, its end is the end of the file (-shortest)
		close(end)
		kill = time.AfterFunc(stopWait, func() { _ = cmd.Process.Kill() })
	}
	for {
		select {
		case <-exited:
			if kill != nil {
				kill.Stop()
			}
			if st, err := os.Stat(path); err == nil && st.Size() < 2000 {
				_ = os.Remove(path) // header only, not a single frame
			}
			return fmt.Errorf("ffmpeg ended (%v): %s", waitErr, msg)
		case <-ctx.Done():
			if kill == nil {
				finish()
			}
			ctx = context.WithoutCancel(ctx)
		case <-tick.C:
			if kill != nil {
				continue
			}
			now := time.Now()
			if pcm != nil {
				if b := sound.next(now.Sub(start), pcm.take()); len(b) > 0 && !out.add(b) {
					r.Log.Warn("recording: FFmpeg is stuck")
					_ = cmd.Process.Kill()
				}
			}
			if now.Sub(checked) > 10*time.Second {
				checked = now
				if freeBytes(r.Dir) < minFree {
					finish()
				}
			}
		}
	}
}

type pcmQueue struct {
	limit int

	mu sync.Mutex
	b  []byte
}

// add reports whether there was room.
func (q *pcmQueue) add(p []byte) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.b) >= q.limit {
		return false
	}
	q.b = append(q.b, p...)
	return true
}

func (q *pcmQueue) take() []byte {
	q.mu.Lock()
	defer q.mu.Unlock()
	b := q.b
	q.b = nil
	return b
}

func (q *pcmQueue) reset() { _ = q.take() }

var nameRe = regexp.MustCompile(`^winstream-[0-9_-]+\.mp4$`)

// Path returns the full path of a finished or running recording; anything else is rejected.
func (r *Recorder) Path(name string) (string, bool) {
	if !nameRe.MatchString(name) {
		return "", false
	}
	p := filepath.Join(r.Dir, name)
	_, err := os.Stat(p)
	return p, err == nil
}

// Files lists all recordings, newest first.
func (r *Recorder) Files() []File {
	out := []File{}
	entries, _ := os.ReadDir(r.Dir)
	for _, e := range entries {
		if st, err := e.Info(); err == nil && nameRe.MatchString(e.Name()) {
			out = append(out, File{strings.TrimSpace(e.Name()), st.Size(), st.ModTime()})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out
}

var procFree = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")

func freeBytes(dir string) uint64 {
	for { // the folder is created with the first recording
		if _, err := os.Stat(dir); err == nil || filepath.Dir(dir) == dir {
			break
		}
		dir = filepath.Dir(dir)
	}
	p, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return 0
	}
	var free uint64
	procFree.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&free)), 0, 0)
	return free
}

// Delete removes a recording. Windows refuses while the file is being written.
func (r *Recorder) Delete(path string) error { return os.Remove(path) }
