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
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	"winstream/server/internal/capture"
	"winstream/server/internal/config"
	"winstream/server/internal/display"
	"winstream/server/internal/httpserver"
	"winstream/server/internal/input"
	"winstream/server/internal/stream"
	"winstream/server/internal/winmgmt"
	"winstream/web"
)

var version = "0.2.9"

func main() {
	cfgPath := flag.String("config", "config.yaml", "Pfad zur Konfigurationsdatei")
	webDir := flag.String("web", "", "Frontend aus diesem Verzeichnis statt eingebettet ausliefern (Entwicklung)")
	printArgs := flag.Bool("print-ffmpeg", false, "FFmpeg-Kommandozeile ausgeben und beenden")
	logPath := flag.String("log", "", "in diese Datei loggen statt auf stderr (Autostart ohne Konsole)")
	flag.Parse()

	var out io.Writer = os.Stderr
	if *logPath != "" {
		f, err := os.OpenFile(*logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			os.Exit(3) // 2 ist bei Go der Exit-Code einer Panic
		}
		defer f.Close()
		out = f
		stdlog.SetOutput(f)                               // Meldungen von net/http (z. B. TLS-Fehler) ebenfalls in die Datei
		_ = debug.SetCrashOutput(f, debug.CrashOptions{}) // Panics landen sonst im Nichts (kein Konsolenfenster)
	}
	log := slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if err := run(log, *cfgPath, *webDir, *printArgs); err != nil {
		log.Error("Abbruch", "err", err)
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
	// Der Adapterindex kann sich zur Laufzeit ÃƒÆ’Ã‚Â¤ndern (z. B. wenn ein anderer Monitor Hauptbildschirm wird),
	// deshalb wird er bei jedem Encoder-Start und jeder Positionsabfrage neu bestimmt.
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
			"size", fmt.Sprintf("%dx%d", o.Rect.W(), o.Rect.H()), "aktiv", o.Index == cfg.Capture.Output)
	}
	if cfg.Capture.Output >= len(outs) {
		return fmt.Errorf("capture.output %d: Adapter %d hat nur %d Monitor(e)", cfg.Capture.Output, adapter, len(outs))
	}
	if printArgs {
		os.Stdout.WriteString(cfg.FFmpeg)
		for _, a := range capture.Args(cfg, adapter) {
			os.Stdout.WriteString(" " + a)
		}
		os.Stdout.WriteString("\n")
		return nil
	}

	hub := stream.NewHub(log, func(ctx context.Context, onPacket func(capture.Packet)) error {
		a, err := display.ResolveAdapter(cfg.Capture.Adapter)
		if err != nil {
			return err
		}
		return capture.Run(ctx, cfg, a, log, onPacket)
	})
	defer hub.Stop()

	var static fs.FS = web.Files
	if webDir != "" {
		static = os.DirFS(webDir)
	}
	srv := &http.Server{
		Addr: cfg.Listen,
		Handler: (&httpserver.Server{Log: log, Hub: hub, Static: static, Version: version, Gather: func() (int, error) {
			a, err := display.ResolveAdapter(cfg.Capture.Adapter)
			if err != nil {
				return 0, err
			}
			r, err := display.OutputRect(a, cfg.Capture.Output)
			if err != nil {
				return 0, err
			}
			return winmgmt.Gather(r), nil
		}, NewInput: func() *input.Session {
			return input.NewSession(input.Windows{}, func() (display.Rect, error) {
				a, err := display.ResolveAdapter(cfg.Capture.Adapter)
				if err != nil {
					return display.Rect{}, err
				}
				return display.OutputRect(a, cfg.Capture.Output)
			})
		}}).Handler(),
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
		cert, err := tls.LoadX509KeyPair(cfg.TLS.Cert, cfg.TLS.Key)
		if err != nil {
			return err
		}
		srv.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	case "off":
		log.Warn("TLS aus: WebCodecs braucht HTTPS, nur hinter einem TLS-Proxy (Caddy) verwenden")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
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
