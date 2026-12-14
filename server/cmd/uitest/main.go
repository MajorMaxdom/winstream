// uitest checks the page in an invisible browser against the running server.
// A local proxy (127.0.0.1 only) signs the test in and adds a test script to the page.
package main

import (
	"bytes"
	"context"
	"crypto/tls"
	_ "embed"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"winstream/server/internal/audio"
	"winstream/server/internal/auth"
	"winstream/server/internal/desk"
	"winstream/server/internal/testbrowser"
)

//go:embed test.js
var script []byte

var query = "?screen=1"

func main() {
	target := flag.String("url", "https://localhost:8443", "winstream")
	authFile := flag.String("auth", `data\auth.json`, "password file of the server")
	browser := flag.String("browser", `C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`, "Chromium browser")
	shot := flag.String("shot", "", "store a screenshot of the settings here (PNG)")
	tone := flag.Bool("audio", false, "check the sound too (something has to be playing on the server)")
	freeze := flag.Bool("freeze", false, "only check whether the page notices a silent connection and reconnects")
	detach := flag.Bool("detach", false, "only check whether an open page brings the desktop back after RDP was closed")
	manage := flag.Bool("shot-manage", false, "-shot shows the manage panel")
	app := flag.Bool("app", false, "check the stream page of program 0 of the apps list (Appstream) instead of a screen")
	startPg := flag.Bool("start", false, "check the start page (Appstream)")
	menu := flag.String("shot-menu", "", "only -shot: the open menu at this edge (left, right, top or bottom)")
	flag.StringVar(&webDir, "web", "", "take the page from this folder instead of the server (test before deploying)")
	flag.Parse()
	if *manage {
		shotView = "&manage"
	}
	if *menu != "" {
		shotView += "&menu=" + *menu
	}
	if *app {
		query = "?app=0"
	}
	if *startPg {
		query = ""
	}
	if *freeze {
		query += "&freeze"
	}
	if *detach {
		query += "&detach"
		defer func() { _ = desk.TakeBack() }() // in case the page did not manage
	}
	if *tone {
		query += "&audio"
	}
	if err := run(*target, *authFile, *browser, *shot); err != nil {
		fmt.Fprintln(os.Stderr, "FAILED:", err)
		os.Exit(1)
	}
}

// freezer silences all connections opened so far without closing them (like a Wi-Fi outage).
type freezer struct {
	net.Listener
	mu    sync.Mutex
	conns []*frozenConn
}

type frozenConn struct {
	net.Conn
	mu     sync.Mutex
	frozen bool
}

func (f *freezer) Accept() (net.Conn, error) {
	c, err := f.Listener.Accept()
	if err != nil {
		return nil, err
	}
	fc := &frozenConn{Conn: c}
	f.mu.Lock()
	f.conns = append(f.conns, fc)
	f.mu.Unlock()
	return fc, nil
}

func (f *freezer) freeze() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.conns {
		c.mu.Lock()
		c.frozen = true
		c.mu.Unlock()
	}
}

func (c *frozenConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.frozen {
		return len(p), nil // swallowed
	}
	return c.Conn.Write(p)
}

func (c *frozenConn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.frozen {
		return nil // the browser does not learn about the end either
	}
	return c.Conn.Close()
}

// viewTok is the token of the view-only link the guest's browser uses.
var viewTok atomic.Value

// shotView selects the panel for -shot: "" = settings, "&manage" = manage.
var shotView string

func addScript(page []byte) []byte {
	return bytes.Replace(page, []byte("</body>"), []byte(`<script src="uitest.js"></script></body>`), 1)
}

// webDir is the folder the page comes from, empty = from the server.
var webDir string

func run(target, authFile, browser, shot string) error {
	u, err := url.Parse(target)
	if err != nil {
		return err
	}
	tok, err := auth.LocalToken(authFile)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:9558")
	if err != nil {
		return err
	}
	fz := &freezer{Listener: ln}
	done := make(chan string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /uitest", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		select {
		case done <- string(b):
		default:
		}
	})
	mux.HandleFunc("POST /freeze", func(http.ResponseWriter, *http.Request) { time.AfterFunc(300*time.Millisecond, fz.freeze) })
	mux.HandleFunc("POST /detach", func(http.ResponseWriter, *http.Request) { _ = desk.Leave() })
	// Listens to what arrives in the virtual sound card and answers with the peak level.
	mux.HandleFunc("POST /listen", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
		defer cancel()
		peak, err := audio.MicPeak(ctx)
		if err != nil {
			peak = -1
		}
		_, _ = fmt.Fprint(w, peak)
	})
	mux.HandleFunc("GET /uitest.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = w.Write(script)
	})
	ready := make(chan struct{}, 1)
	mux.HandleFunc("POST /ready", func(http.ResponseWriter, *http.Request) { ready <- struct{}{} })
	mux.HandleFunc("GET /hold", func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-ready:
		case <-r.Context().Done():
		}
	})
	guestDone := make(chan string, 1)
	mux.HandleFunc("POST /guestresult", func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		guestDone <- string(b)
	})
	// Opens a view-only link in a second browser, while the first one is the host. Answers with the result.
	mux.HandleFunc("POST /guest", func(w http.ResponseWriter, r *http.Request) {
		link, _ := io.ReadAll(r.Body)
		viewTok.Store(string(link))
		dir, err := testbrowser.Profile("uitest-guest")
		if err != nil {
			return
		}
		c := exec.Command(browser, "--headless=new", "--no-first-run", "--user-data-dir="+dir, "--window-size=1280,800", "http://127.0.0.1:9558/?guest")
		_ = c.Start()
		select {
		case s := <-guestDone:
			_, _ = io.WriteString(w, s)
		case <-time.After(20 * time.Second):
			_, _ = io.WriteString(w, "FAILED guest page does not answer")
		}
		_ = c.Process.Kill()
		_ = c.Wait()
		go func() { time.Sleep(time.Second); _ = os.RemoveAll(dir) }()
	})
	proxy := &httputil.ReverseProxy{
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}, // localhost only
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(u)
			p.Out.Host = u.Host
			p.Out.Header.Set("Cookie", auth.CookieName+"="+tok)
			if strings.HasPrefix(p.In.Host, "127.") { // the guest's browser
				p.Out.Header.Set("Cookie", auth.ViewCookie+"="+viewTok.Load().(string))
			}
			p.Out.Header.Del("Accept-Encoding")
			if p.In.Header.Get("Origin") != "" {
				p.Out.Header.Set("Origin", target)
			}
		},
		ModifyResponse: func(r *http.Response) error {
			if r.Request.URL.Path != "/" {
				return nil
			}
			b, err := io.ReadAll(r.Body)
			if err != nil {
				return err
			}
			b = addScript(b)
			r.Body = io.NopCloser(bytes.NewReader(b))
			r.ContentLength = int64(len(b))
			r.Header.Set("Content-Length", fmt.Sprint(len(b)))
			return nil
		},
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		switch {
		case name == "" && r.URL.RawQuery == "":
			name = "start.html"
		case name == "" || name == "desktop":
			name = "index.html"
		}
		if webDir != "" && filepath.IsLocal(name) {
			if b, err := os.ReadFile(filepath.Join(webDir, name)); err == nil {
				if typ, ok := map[string]string{".html": "text/html; charset=utf-8", ".js": "text/javascript", ".css": "text/css"}[filepath.Ext(name)]; ok {
					w.Header().Set("Content-Type", typ)
				}
				_, _ = w.Write(addScript(b))
				return
			}
		}
		proxy.ServeHTTP(w, r)
	})
	srv := &http.Server{Handler: mux}
	srv.SetKeepAlivesEnabled(false) // otherwise the result would be sent over a silenced connection
	go func() { _ = srv.Serve(fz) }()
	defer srv.Close()

	dir, err := testbrowser.Profile("uitest")
	if err != nil {
		return err
	}
	// The fake microphone of newer Chromium versions is silent (Edge 159): it plays a tone from a file instead.
	tone := filepath.Join(dir, "tone.wav")
	if err := os.WriteFile(tone, toneWAV(), 0o600); err != nil {
		return err
	}
	defer func() { time.Sleep(time.Second); _ = os.RemoveAll(dir) }()
	start := func(args ...string) *exec.Cmd {
		c := exec.Command(browser, append([]string{"--headless=new", "--no-first-run", "--autoplay-policy=no-user-gesture-required", "--mute-audio", "--disable-audio-output", "--use-fake-device-for-media-stream", "--use-fake-ui-for-media-stream", "--use-file-for-fake-audio-capture=" + tone, "--user-data-dir=" + dir, "--window-size=2560,1440"}, args...)...)
		_ = c.Start()
		return c
	}
	check := func() error {
		c := start("http://localhost:9558/" + query)
		defer func() { _ = c.Process.Kill(); _ = c.Wait() }()
		select {
		case s := <-done:
			fmt.Println(s)
			if !bytes.HasSuffix([]byte(s), []byte("ALL OK")) {
				return fmt.Errorf("UI test failed")
			}
		case <-time.After(150 * time.Second):
			return fmt.Errorf("no answer from the browser")
		}
		return nil
	}
	if !strings.Contains(shotView, "menu=") {
		if err := check(); err != nil {
			return err
		}
	}
	if shot != "" {
		time.Sleep(time.Second)
		s := start("--screenshot="+shot, "--timeout=20000", "http://localhost:9558/?screen=1&shot"+shotView)
		t := time.AfterFunc(30*time.Second, func() { _ = s.Process.Kill() })
		_ = s.Wait()
		t.Stop()
	}
	return nil
}

// toneWAV returns 2 s of a 440 Hz tone at half volume: 48 kHz, mono, 16 bit.
func toneWAV() []byte {
	const rate, n = 48000, 2 * 48000
	b := make([]byte, 44+2*n)
	le16 := func(o int, v uint16) { b[o], b[o+1] = byte(v), byte(v>>8) }
	le32 := func(o int, v uint32) { le16(o, uint16(v)); le16(o+2, uint16(v>>16)) }
	copy(b, "RIFF")
	le32(4, uint32(36+2*n))
	copy(b[8:], "WAVEfmt ")
	le32(16, 16)
	le16(20, 1) // PCM
	le16(22, 1) // mono
	le32(24, rate)
	le32(28, rate*2)
	le16(32, 2)
	le16(34, 16)
	copy(b[36:], "data")
	le32(40, 2*n)
	for i := range n {
		le16(44+2*i, uint16(int16(16000*math.Sin(2*math.Pi*440*float64(i)/rate))))
	}
	return b
}
