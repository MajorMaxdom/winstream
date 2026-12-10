package testbrowser

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"winstream/web"
)

// One wrong quote in a script makes the whole page dead, and everybody connected loses the desktop. So the page is
// opened in a real browser before anything is deployed (build.ps1 runs the tests first).
const probe = `<script>
const errors = [];
addEventListener("error", (e) => errors.push(e.message ? e.message + " " + e.filename + ":" + e.lineno : "cannot load " + (e.target.src || e.target.href)), true);
addEventListener("load", () => setTimeout(async () => {
  for (const f of ["audio-worklet.js", "mic-worklet.js", "login.js", "boot.js"]) { // not loaded by the page right away
    try { new Function(await (await fetch(f)).text()); } catch (e) { errors.push(f + ": " + e); }
  }
  if (RDP) {
    const b = document.getElementById("btn-console");
    for (let i = 0; i < 40 && b.hidden; i++) await new Promise((r) => setTimeout(r, 250));
    const seen = !b.hidden;
    b.click();
    await new Promise((r) => setTimeout(r, 1000));
    await fetch("result", { method: "POST", body: errors.join("\n") + (seen ? "button, " : "no button, ") + document.getElementById("message-text").textContent });
    return;
  }
  const text = document.getElementById("message-text").textContent;
  await fetch("result", { method: "POST", body: errors.join("\n") + (STARTS ? document.getElementById("status").dataset.state === "connecting" || /again/.test(document.getElementById("status-text").textContent) ? "" : "page did not start: " + text : "boot: " + text) });
}, 2500));
</script>`

func openPage(t *testing.T, starts bool, rdp *http.HandlerFunc, change func(name string, b []byte) []byte) string {
	t.Helper()
	browser := filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft", "Edge", "Application", "msedge.exe")
	if _, err := os.Stat(browser); err != nil {
		t.Skip("Edge is missing")
	}
	got := make(chan string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /result", func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		select {
		case got <- string(b):
		default:
		}
	})
	if rdp != nil {
		mux.Handle("GET /healthz", *rdp)
		mux.Handle("POST /api/console", *rdp)
	}
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Path[1:]
		if name == "" {
			name = "index.html"
		}
		b, err := web.Files.ReadFile(name)
		if err != nil { // also /ws and /healthz: the server counts as unreachable
			http.NotFound(w, r)
			return
		}
		b = change(name, b)
		if name == "index.html" {
			b = bytes.Replace(b, []byte("<head>"), []byte(fmt.Sprintf("<head><script>const STARTS = %v, RDP = %v</script>", starts, rdp != nil)+probe), 1)
		}
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(b))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	dir, err := Profile("pagetest")
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command(browser, "--headless=new", "--no-first-run", "--mute-audio", "--user-data-dir="+dir, srv.URL+"/")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = c.Process.Kill()
		_ = c.Wait()
		time.Sleep(500 * time.Millisecond) // Edge's child processes let go of the files
		_ = os.RemoveAll(dir)
	}()
	select {
	case s := <-got:
		return s
	case <-time.After(60 * time.Second):
		t.Fatal("no answer from the browser")
		return ""
	}
}

func TestPageStarts(t *testing.T) {
	if s := openPage(t, true, nil, func(_ string, b []byte) []byte { return b }); s != "" {
		t.Fatal(s)
	}
}

// A broken script must not leave a dead page: boot.js says so and reloads.
func TestBrokenPageRecovers(t *testing.T) {
	s := openPage(t, false, nil, func(name string, b []byte) []byte {
		if name == "manage.js" {
			return append(b, `const x = "a "b" c";`...)
		}
		return b
	})
	if !bytes.Contains([]byte(s), []byte("SyntaxError")) || !bytes.Contains([]byte(s), []byte("boot: This page could not start")) {
		t.Fatalf("got %q", s)
	}
}

// With the session in RDP the page says why there is no picture and offers to bring the desktop back.
func TestDesktopInRDP(t *testing.T) {
	var back atomic.Bool
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			back.Store(true)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"status":"session","text":"x","detached":true}`)
	})
	s := openPage(t, true, &h, func(_ string, b []byte) []byte { return b })
	if !bytes.HasPrefix([]byte(s), []byte("button, Windows is being used over Remote Desktop")) || !back.Load() {
		t.Fatalf("got %q, request arrived: %v", s, back.Load())
	}
}
