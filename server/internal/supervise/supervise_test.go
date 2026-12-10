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
		name, polls, want string // je Prüfung ein Zeichen: o = ok, - = keine Antwort, s = keine Bilder, r = RDP
	}{
		{"gesund", "ooooo", "....."},
		{"hängt", "o---", "...X"},
		{"einzelne Aussetzer", "--o--o", "......"},
		{"RDP ist kein Grund", "rrrrrr", "......"},
		{"keine Bilder", "osss", "...X"},
		{"keine Bilder, höchstens alle 10 min", "ssssssss", "..X....."},
		{"gemischt zählt nicht zusammen", "-s-s-s", "......"},
		{"Hänger trotz Pause", "sss---", "..X..X"},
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
			t.Errorf("%s: %s, erwartet %s", c.name, got, c.want)
		}
	}
	j := &judge{lastStream: now.Add(-streamPause)}
	if j.add(now, health.Stream); j.add(now, health.Stream) != "" || j.add(now, health.Stream) == "" {
		t.Error("nach der Pause ist wieder ein Neustart erlaubt")
	}
}

func TestNextDelay(t *testing.T) {
	d := time.Duration(0)
	for _, want := range []int{1, 2, 4, 8, 16, 32, 60, 60} {
		if d = nextDelay(d, time.Second); d != time.Duration(want)*time.Second {
			t.Fatalf("%v, erwartet %d s", d, want)
		}
	}
	if nextDelay(d, stableUptime) != minDelay {
		t.Error("nach langer Laufzeit wieder sofort starten")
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
		t.Errorf("ohne Server %q", got)
	}
}

// Schließt der Aufpasser das Job-Objekt (oder stirbt er), muss auch der Server enden.
func TestJobKills(t *testing.T) {
	if n := unsafe.Sizeof(jobLimits{}); n != 144 {
		t.Fatalf("Struktur %d Bytes, erwartet 144", n)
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
		t.Error("Prozess lief nach dem Schließen weiter")
	}
}
