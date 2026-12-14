// winstream: stream the Windows desktop to the browser with NVENC and WebSocket.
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
	"winstream/server/internal/desk"
	"winstream/server/internal/display"
	"winstream/server/internal/health"
	"winstream/server/internal/httpserver"
	"winstream/server/internal/input"
	"winstream/server/internal/logfile"
	"winstream/server/internal/record"
	"winstream/server/internal/screens"
	"winstream/server/internal/secure"
	"winstream/server/internal/supervise"
	"winstream/web"
)

var version = "2.1.0"

func main() {
	cfgPath := flag.String("config", "config.yaml", "path of the configuration file")
	webDir := flag.String("web", "", "serve the frontend from this folder instead of the embedded one (development)")
	printArgs := flag.Bool("print-ffmpeg", false, "print the FFmpeg command line and exit")
	logPath := flag.String("log", "", "log to this file instead of stderr (autostart without a console)")
	watch := flag.Bool("watch", false, "supervisor: starts winstream as a child process and restarts it after a crash or hang (autostart)")
	secureBroker := flag.Bool("secure", false, "helper for UAC dialogs and the lock screen: runs as SYSTEM (task winstream-secure) and starts the agent in the console session")
	secureAgent := flag.Bool("secure-agent", false, "agent on the secure desktop, started by -secure")
	flag.Parse()
	if *watch {
		runWatch(*cfgPath, *logPath)
		return
	}
	if *secureBroker || *secureAgent {
		runSecure(*secureAgent, *logPath)
		return
	}

	var out io.Writer = os.Stderr
	if *logPath != "" {
		// Otherwise panics would vanish (there is no console window).
		f, err := logfile.Open(*logPath, logfile.MaxSize,
			func(f *os.File) { _ = debug.SetCrashOutput(f, debug.CrashOptions{}) },
			func() { _ = debug.SetCrashOutput(nil, debug.CrashOptions{}) })
		if err != nil {
			os.Exit(3) // 2 is the exit code of a panic in Go
		}
		defer f.Close()
		out = f
		stdlog.SetOutput(f) // messages of net/http (for example TLS errors) go to the file too
	}
	log := slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if err := run(log, *cfgPath, *webDir, *printArgs); err != nil {
		log.Error("giving up", "err", err)
		os.Exit(1)
	}
}

// runWatch runs as a scheduled task and keeps the actual server alive.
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
		log.Error("supervisor", "err", err)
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
	// Adapter and output indices change at run time (different primary screen, virtual monitors), so they are
	// looked up by the name of the monitor for every encoder start (see screens).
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
		log.Info("monitor", "output", o.Index, "name", o.Name, "pos", fmt.Sprintf("%d,%d", o.Rect.Left, o.Rect.Top),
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

	// Behind Caddy (tls.mode off) the browser still sees HTTPS: the cookie is always "Secure".
	au := auth.New(filepath.Join(cfg.DataDir, "auth.json"), true, log)
	if on, err := au.Enabled(); err != nil {
		log.Error("password file damaged, access blocked", "err", err)
	} else if !on {
		log.Warn("no password set: everybody in the LAN can control the desktop (scripts/set-password.ps1)")
	}

	clip, err := clipboard.Start()
	if err != nil {
		log.Warn("no shared clipboard", "err", err)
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
		Cursor:  &cursor.Watcher{Secure: secure.CursorPos},
		Mic:     &audio.Mic{}, Recorder: rec, Restart: restart,
		Health: func() health.Report {
			return health.Check(func() error { _, err := display.ResolveAdapter(cfg.Capture.Adapter); return err }, scr.Stalled)
		},
		Audio: &audio.Streamer{Log: log, FFmpeg: cfg.FFmpeg},
		NewInput: func(rect func() (display.Rect, error)) *input.Session {
			return input.NewSession(&secure.Injector{Local: input.Windows{}}, rect)
		}}
	rec.Changed = handler.RecordingChanged
	if cfg.LockAfter > 0 {
		go (&desk.AutoLeave{Log: log, After: time.Duration(cfg.LockAfter) * time.Minute, Busy: handler.Busy}).Run(ctx)
	}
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
		log.Info("self-signed certificate", "file", path)
		srv.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	case "file":
		cert, err := httpserver.NewReloader(cfg.TLS.Cert, cfg.TLS.Key, log)
		if err != nil {
			return err
		}
		srv.TLSConfig = &tls.Config{GetCertificate: cert.Get, MinVersion: tls.VersionTLS12}
	case "off":
		log.Warn("TLS off: WebCodecs needs HTTPS, only use this behind a TLS proxy (Caddy)")
	}

	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.Listen, "tls", cfg.TLS.Mode)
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
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// runSecure runs the helper for the secure desktop: the broker as SYSTEM in session 0, or the agent it starts.
func runSecure(agent bool, logPath string) {
	var out io.Writer = os.Stderr
	if logPath != "" {
		out = logfile.Append(logPath)
	}
	log := slog.New(slog.NewTextHandler(out, nil))
	if agent {
		log = log.With("part", "agent")
		display.SetDPIAware() // SendInput and the pointer position in real pixels, like the server
		if err := secure.RunAgent(log); err != nil {
			log.Error("agent", "err", err)
			os.Exit(1)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var args []string
	if logPath != "" {
		args = []string{"-log", logPath}
	}
	if err := secure.RunBroker(ctx, log.With("part", "broker"), append([]string{"-secure-agent"}, args...)); err != nil {
		log.Error("broker", "err", err)
		os.Exit(1)
	}
}
