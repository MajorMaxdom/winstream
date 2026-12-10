package supervise

import (
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"winstream/server/internal/health"
)

func TestJudge(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		name, polls, want string // one character per check: o = ok, - = no answer, s = no pictures, r = RDP
	}{
		{"healthy", "ooooo", "....."},
		{"hangs", "o---", "...X"},
		{"single dropouts", "--o--o", "......"},
		{"RDP is no reason", "rrrrrr", "......"},
		{"no pictures", "osss", "...X"},
		{"no pictures, at most every 10 min", "ssssssss", "..X....."},
		{"mixed does not add up", "-s-s-s", "......"},
		{"hang despite the pause", "sss---", "..X..X"},
	} {
		j, got := &judge{}, ""
		for i, p := range c.polls {
			st := map[rune]string{'o': health.OK, '-': "", 's': health.Stream, 'r': health.Session}[p]
			if j.add(now.Add(time.Duration(i)*pollEvery), st) != "" {
				got += "X"
			} else {
				got += "."
			}
		}
		if got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
	j := &judge{lastStream: now.Add(-streamPause)}
	if j.add(now, health.Stream); j.add(now, health.Stream) != "" || j.add(now, health.Stream) == "" {
		t.Error("after the pause a restart is allowed again")
	}
}

func TestNextDelay(t *testing.T) {
	d := time.Duration(0)
	for _, want := range []int{1, 2, 4, 8, 16, 32, 60, 60} {
		if d = nextDelay(d, time.Second); d != time.Duration(want)*time.Second {
			t.Fatalf("%v, want %d s", d, want)
		}
	}
	if nextDelay(d, stableUptime) != minDelay {
		t.Error("start at once again after running for long")
	}
}

func TestProber(t *testing.T) {
	body := `{"status":"session"}`
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(503)
		_, _ = w.Write([]byte(body))
	}))
	p := prober(strings.TrimPrefix(s.URL, "https://"), true)
	if got := p(); got != "session" {
		t.Errorf("%q", got)
	}
	s.Close()
	if got := p(); got != "" {
		t.Errorf("without a server %q", got)
	}
}

// When the supervisor closes the job object (or dies), the server has to end too.
func TestJobKills(t *testing.T) {
	if n := unsafe.Sizeof(jobLimits{}); n != 144 {
		t.Fatalf("structure %d bytes, erwartet 144", n)
	}
	job, err := newJob()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("ping", "-n", "30", "127.0.0.1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := assign(job, cmd.Process.Pid); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	syscall.CloseHandle(job)
	_ = cmd.Wait()
	if time.Since(start) > 3*time.Second {
		t.Error("process kept running after closing")
	}
}
