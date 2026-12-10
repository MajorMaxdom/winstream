// uitest prüft das Einstellungsfenster in einem unsichtbaren Browser gegen den laufenden Server.
// Ein lokaler Proxy (nur 127.0.0.1) meldet den Test an und fügt ein Bedienskript in die Seite ein.
package main

import (
	"bytes"
	"crypto/tls"
	_ "embed"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"time"

	"winstream/server/internal/auth"
)

//go:embed test.js
var script []byte

var query = "?screen=1"

func main() {
	target := flag.String("url", "https://localhost:8443", "winstream")
	authFile := flag.String("auth", `C:\src\winstream\data\auth.json`, "Passwortdatei des Servers")
	browser := flag.String("browser", `C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`, "Chromium-Browser")
	shot := flag.String("shot", "", "Bildschirmfoto der Einstellungen hier ablegen (PNG)")
	tone := flag.Bool("audio", false, "auch den Ton prüfen (auf dem Server muss etwas zu hören sein)")
	flag.Parse()
	if *tone {
		query += "&audio"
	}
	if err := run(*target, *authFile, *browser, *shot); err != nil {
		fmt.Fprintln(os.Stderr, "FEHLER:", err)
		os.Exit(1)
	}
}

func run(target, authFile, browser, shot string) error {
	u, err := url.Parse(target)
	if err != nil {
		return err
	}
	tok, err := auth.LocalToken(authFile)
	if err != nil {
		return err
	}
	done := make(chan string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /uitest", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		select {
		case done <- string(b):
		default:
		}
	})
	mux.HandleFunc("GET /uitest.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = w.Write(script)
	})
	mux.Handle("/", &httputil.ReverseProxy{
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}, // nur localhost
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(u)
			p.Out.Host = u.Host
			p.Out.Header.Set("Cookie", auth.CookieName+"="+tok)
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
			b = bytes.Replace(b, []byte("</body>"), []byte(`<script src="uitest.js"></script></body>`), 1)
			r.Body = io.NopCloser(bytes.NewReader(b))
			r.ContentLength = int64(len(b))
			r.Header.Set("Content-Length", fmt.Sprint(len(b)))
			r.Header.Del("Content-Security-Policy")
			return nil
		},
	})
	srv := &http.Server{Addr: "127.0.0.1:9558", Handler: mux}
	go func() { _ = srv.ListenAndServe() }()
	defer srv.Close()

	dir, err := os.MkdirTemp("", "uitest")
	if err != nil {
		return err
	}
	defer func() { time.Sleep(time.Second); _ = os.RemoveAll(dir) }()
	start := func(args ...string) *exec.Cmd {
		c := exec.Command(browser, append([]string{"--headless=new", "--no-first-run", "--autoplay-policy=no-user-gesture-required", "--mute-audio", "--user-data-dir=" + dir, "--window-size=2560,1440"}, args...)...)
		_ = c.Start()
		return c
	}
	c := start("http://localhost:9558/" + query)
	defer func() { _ = c.Process.Kill(); _ = c.Wait() }()
	select {
	case s := <-done:
		fmt.Println(s)
		if !bytes.HasSuffix([]byte(s), []byte("ALLE OK")) {
			return fmt.Errorf("Bedientest nicht bestanden")
		}
	case <-time.After(60 * time.Second):
		return fmt.Errorf("keine Antwort vom Browser")
	}
	if shot != "" {
		_ = c.Process.Kill()
		_ = c.Wait()
		time.Sleep(time.Second)
		s := start("--screenshot="+shot, "--timeout=9000", "http://localhost:9558/?screen=1&shot")
		t := time.AfterFunc(30*time.Second, func() { _ = s.Process.Kill() })
		_ = s.Wait()
		t.Stop()
	}
	return nil
}
