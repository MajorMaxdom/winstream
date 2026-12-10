package record

import (
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"winstream/server/internal/display"
)

// Records the first monitor for 8 s (only with WINSTREAM_RECORD=1).
func TestLiveRecording(t *testing.T) {
	if os.Getenv("WINSTREAM_RECORD") == "" {
		t.Skip("only with WINSTREAM_RECORD=1")
	}
	for _, sound := range []bool{true, false} {
		t.Run(map[bool]string{true: "sound", false: "silent"}[sound], func(t *testing.T) { record(t, sound) })
	}
}

func record(t *testing.T, sound bool) {
	r := &Recorder{Log: slog.Default(), FFmpeg: "ffmpeg", Dir: t.TempDir(), Changed: func() {},
		Hold: func(int) (*Screen, error) {
			return &Screen{Release: func() {}, Output: func() (int, int, error) {
				a, err := display.ResolveAdapter(-1)
				return a, 0, err
			}}, nil
		}}
	if err := r.Start(0, sound); err != nil {
		t.Fatal(err)
	}
	time.Sleep(8 * time.Second)
	start := time.Now()
	r.Stop()
	took := time.Since(start)
	f := r.Files()
	if len(f) != 1 {
		t.Fatal(f)
	}
	p, _ := r.Path(f[0].Name)
	if keep := os.Getenv("WINSTREAM_RECORD_KEEP"); keep != "" {
		b, _ := os.ReadFile(p)
		_ = os.WriteFile(keep, b, 0o644)
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=duration", "-of", "csv=p=0", p).CombinedOutput()
	t.Logf("stopped after %v, %d bytes, durations %q %v", took, f[0].Size, out, err)
	streams := strings.Fields(string(out))
	if want := map[bool]int{true: 2, false: 1}[sound]; len(streams) != want {
		t.Errorf("%d streams, want %d", len(streams), want)
	}
	for _, s := range streams {
		if d, err := strconv.ParseFloat(strings.Trim(s, ","), 64); err != nil || d < 7 || d > 9 {
			t.Errorf("duration %q, want about 8 s", s)
		}
	}
	if took > 3*time.Second {
		t.Error("stopping takes too long")
	}
}
