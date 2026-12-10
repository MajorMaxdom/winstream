// winstream: Windows-Desktop per NVENC und WebSocket in den Browser streamen.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	stdlog "log"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"syscall"
	"time"

	"winstream/server/internal/audio"
	"winstream/server/internal/auth"
	"winstream/server/internal/capture"
	"winstream/server/internal/clipboard"
	"winstream/server/internal/config"
	"winstream/server/internal/cursor"
	"winstream/server/internal/display"
	"winstream/server/internal/health"
	"winstream/server/internal/httpserver"
	"winstream/server/internal/input"
	"winstream/server/internal/logfile"
	"winstream/server/internal/record"
	"winstream/server/internal/screens"
	"winstream/server/internal/supervise"
	"winstream/web"
)

var version = "0.21.0"

func main() {
	cfgPath := flag.String("config", "config.yaml", "Pfad zur Konfigurationsdatei")
	webDir := flag.String("web", "", "Frontend aus diesem Verzeichnis statt eingebettet ausliefern (Entwicklung)")
	printArgs := flag.Bool("print-ffmpeg", false, "FFmpeg-Kommandozeile ausgeben und beenden")
	logPath := flag.String("log", "", "in diese Datei loggen statt auf stderr (Autostart ohne Konsole)")
	watch := flag.Bool("watch", false, "Aufpasser: startet winstream als Kindprozess und nach Absturz oder Hänger neu (Autostart)")
	flag.Parse()
	if *watch {
		runWatch(*cfgPath, *logPath)
		return
	}

	var out io.Writer = os.Stderr
	if *logPath != "" {
		// Panics landen sonst im Nichts (kein Konsolenfenster).
		f, err := logfile.Open(*logPath, logfile.MaxSize,
			func(f *os.File) { _ = debug.SetCrashOutput(f, debug.CrashOptions{}) },
			func() { _ = debug.SetCrashOutput(nil, debug.CrashOptions{}) })
		if err != nil {
			os.Exit(3) // 2 ist bei Go der Exit-Code einer Panic
		}
		defer f.Close()
		out = f
		stdlog.SetOutput(f) // Meldungen von net/http (z. B. TLS-Fehler) ebenfalls in die Datei
	}
	log := slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if err := run(log, *cfgPath, *webDir, *printArgs); err != nil {
		log.Error("Abbruch", "err", err)
		os.Exit(1)
	}
}

// runWatch läuft als Aufgabe der Aufgabenplanung und hält den eigentlichen Server am Leben.
func runWatch(cfgPath, logPath string) {
	var out io.Writer = os.Stderr
	if logPath != "" {
		out = logfile.Append(logPath)
	}
	log := slog.New(slog.NewTextHandler(out, nil))
	args := slices.DeleteFunc(slices.Clone(os.Args[1:]), func(a string) bool { return a == "-watch" || a == "--watch" })
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := supervise.Run(ctx, log, args, func() (string, bool, error) {
		cfg, err := config.Load(cfgPath)
		return cfg.Listen, cfg.TLS.Mode != "off", err
	})
	if err != nil {
		log.Error("Aufpasser", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger, cfgPath, webDir string, printArgs bool) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	log.Info("winstream", "version", version, "config", cfgPath)

	display.SetDPIAware()
	// Adapter- und Ausgabeindizes ändern sich zur Laufzeit (anderer Hauptbildschirm, virtuelle Monitore),
	// deshalb werden sie bei jedem Encoder-Start über den Monitornamen neu bestimmt (siehe screens).
	adapter, err := display.ResolveAdapter(cfg.Capture.Adapter)
	if err != nil {
		return err
	}
	log.Info("GPU", "adapter", adapter)
	outs, err := display.Outputs(adapter)
	if err != nil {
		return err
	}
	for _, o := range outs {
		log.Info("Monitor", "output", o.Index, "name", o.Name, "pos", fmt.Sprintf("%d,%d", o.Rect.Left, o.Rect.Top),
			"size", fmt.Sprintf("%dx%d", o.Rect.W(), o.Rect.H()))
	}
	if printArgs {
		os.Stdout.WriteString(cfg.FFmpeg)
		for _, a := range capture.Args(cfg, adapter) {
			os.Stdout.WriteString(" " + a)
		}
		os.Stdout.WriteString("\n")
		return nil
	}

	scr := screens.New(log, cfg)
	defer scr.Stop()

	// Hinter Caddy (tls.mode off) sieht der Browser trotzdem HTTPS: Das Cookie ist immer "Secure".
	au := auth.New(filepath.Join(cfg.DataDir, "auth.json"), true, log)
	if on, err := au.Enabled(); err != nil {
		log.Error("Passwortdatei defekt, Zugang gesperrt", "err", err)
	} else if !on {
		log.Warn("kein Passwort gesetzt: Jeder im LAN kann den Desktop bedienen (scripts/set-password.ps1)")
	}

	clip, err := clipboard.Start()
	if err != nil {
		log.Warn("keine gemeinsame Zwischenablage", "err", err)
		clip = nil
	}

	var static fs.FS = web.Files
	if webDir != "" {
		static = os.DirFS(webDir)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	rec := &record.Recorder{Log: log, FFmpeg: cfg.FFmpeg, Dir: filepath.Join(cfg.DataDir, "recordings"), Hold: scr.Hold}
	defer rec.Stop() // before scr.Stop, so the last file is complete
	var restart func(string) error
	if os.Getenv(supervise.Env) != "" {
		restart = func(target string) error {
			switch target {
			case "winstream":
				time.AfterFunc(200*time.Millisecond, stop) // the supervisor starts it again; let the reply go out first
			case "windows":
				return exec.Command("shutdown.exe", "/r", "/t", "5", "/d", "p:0:0", "/c", "Restart requested in winstream").Run()
			default:
				return fmt.Errorf("unknown target %q", target)
			}
			return nil
		}
	}
	handler := &httpserver.Server{Log: log, Screens: scr, Static: static, Version: version, Auth: au, TrustedProxies: cfg.Proxies(), Clip: clip,
		Started: time.Now(),
		Cursor:  &cursor.Watcher{},
		Mic:     &audio.Mic{}, Recorder: rec, Restart: restart,
		Health: func() health.Report {
			return health.Check(func() error { _, err := display.ResolveAdapter(cfg.Capture.Adapter); return err }, scr.Stalled)
		},
		Audio: &audio.Streamer{Log: log, FFmpeg: cfg.FFmpeg},
		NewInput: func(rect func() (display.Rect, error)) *input.Session {
			return input.NewSession(input.Windows{}, rect)
		}}
	rec.Changed = handler.RecordingChanged
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           handler.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	switch cfg.TLS.Mode {
	case "self":
		cert, path, err := httpserver.SelfSigned(cfg.DataDir)
		if err != nil {
			return err
		}
		log.Info("selbstsigniertes Zertifikat", "datei", path)
		srv.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	case "file":
		cert, err := httpserver.NewReloader(cfg.TLS.Cert, cfg.TLS.Key, log)
		if err != nil {
			return err
		}
		srv.TLSConfig = &tls.Config{GetCertificate: cert.Get, MinVersion: tls.VersionTLS12}
	case "off":
		log.Warn("TLS aus: WebCodecs braucht HTTPS, nur hinter einem TLS-Proxy (Caddy) verwenden")
	}

	errc := make(chan error, 1)
	go func() {
		log.Info("lausche", "addr", cfg.Listen, "tls", cfg.TLS.Mode)
		if srv.TLSConfig != nil {
			errc <- srv.ListenAndServeTLS("", "")
		} else {
			errc <- srv.ListenAndServe()
		}
	}()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("fahre herunter")
	sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
