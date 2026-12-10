// Package config lädt die winstream-Konfiguration aus einer YAML-Datei.
package config

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Listen  string `yaml:"listen"`
	DataDir string `yaml:"data_dir"`
	FFmpeg  string `yaml:"ffmpeg"`
	TLS     TLS    `yaml:"tls"`
	// TrustedProxies: Adressen oder Netze (CIDR) der Reverse-Proxys, deren X-Forwarded-For gilt.
	TrustedProxies []string `yaml:"trusted_proxies"`
	Capture        Capture  `yaml:"capture"`
	Encoder        Encoder  `yaml:"encoder"`
	Screens        Screens  `yaml:"screens"`
}

type Screens struct {
	// Mode beim Verbinden: "auto" (physische Monitore an → diese streamen, sonst virtuelle in Fenstergröße),
	// "physical" oder "virtual".
	Mode string `yaml:"mode"`
	// Max ist die Zahl der Bildschirme, die gleichzeitig in eigenen Browserfenstern laufen können.
	Max int `yaml:"max"`
	// Refresh ist die Bildwiederholrate virtueller Monitore.
	Refresh int `yaml:"refresh"`
	// Framerate ist die Bildrate des Streams (höchstens capture.framerate).
	Framerate int `yaml:"framerate"`
	// Idle: so lange (Sekunden) bleibt ein virtueller Monitor nach dem Trennen bestehen (Neuladen der Seite).
	Idle int `yaml:"idle"`
	// HiDPI: Auflösung nach Display-Pixeln des Clients (Retina, Handy) statt CSS-Pixeln, Windows-Skalierung passend.
	HiDPI bool `yaml:"hidpi"`
	// MaxPixels begrenzt die Auflösung virtueller Monitore (Breite × Höhe), z. B. 3686400 = 2560×1440.
	MaxPixels int `yaml:"max_pixels"`
}

type TLS struct {
	// Mode: "self" (selbstsigniert, automatisch erzeugt), "file" (cert/key) oder "off" (HTTP, z. B. hinter Caddy).
	Mode string `yaml:"mode"`
	Cert string `yaml:"cert"`
	Key  string `yaml:"key"`
}

type Capture struct {
	// Adapter ist der DXGI-Adapterindex; -1 = erste NVIDIA-GPU automatisch suchen.
	Adapter   int  `yaml:"adapter"`
	Output    int  `yaml:"output"`
	Framerate int  `yaml:"framerate"`
	Width     int  `yaml:"width"`  // 0 = native Auflösung
	Height    int  `yaml:"height"` // 0 = native Auflösung
	DrawMouse bool `yaml:"draw_mouse"`
	// DupFrames: ddagrab verdoppelt Bilder, um die Framerate zu halten. false = nur echte Änderungen ausgeben.
	DupFrames bool `yaml:"dup_frames"`
	// Small verkleinert das Bild auf zwei Drittel (Regelung bei langsamem Netz, keine Einstellung).
	Small bool `yaml:"-"`
}

type Encoder struct {
	Preset string `yaml:"preset"`
	Tune   string `yaml:"tune"`
	RC     string `yaml:"rc"`
	// Chroma: "auto" = volle Farbauflösung (4:4:4), wenn jeder Browser am Bildschirm sie dekodieren kann; "420" = nie.
	// capture.Args kennt nur "444", alles andere ist 4:2:0.
	Chroma  string `yaml:"chroma"`
	Bitrate string `yaml:"bitrate"`
	Bufsize string `yaml:"bufsize"`
	GOP     int    `yaml:"gop"`
}

func Default() Config {
	return Config{
		Listen:  ":8443",
		DataDir: "data",
		FFmpeg:  "ffmpeg",
		TLS:     TLS{Mode: "self"},
		// 120 Hz mit Verdoppeln. Bei 60 Hz schwebte der Abfragetakt gegen den Monitortakt (59,95 Hz), und
		// ~9 Frames pro Sekunde kamen eine Bildperiode zu spät. Ohne Verdoppeln kamen bei ruhigem Bild kaum
		// Pakete: Das WLAN des Clients geht dann in den Stromsparmodus, und ein Decoder, der ein Bild
		// zurückhält, zeigt es erst beim nächsten an. Unveränderte Bilder kosten mit VBR fast nichts.
		// Messwerte: CHANGELOG 0.2.2 und 0.2.3.
		Capture: Capture{Adapter: -1, Output: 0, Framerate: 120, DrawMouse: true, DupFrames: true},
		// NVENC verteilt das Budget nach der Nenn-Framerate (120): 40M nominal entspricht ~42 KB pro Frame,
		// real höchstens ~20-25 Mbit/s, bei ruhigem Bild viel weniger (VBR).
		Encoder: Encoder{Preset: "p1", Tune: "ull", RC: "vbr", Chroma: "auto", Bitrate: "40M", Bufsize: "5M", GOP: 600},
		// Virtuelle Monitore: 120 Hz spart gegenüber 60 Hz rund 11 ms, weil Windows neue Bilder früher zusammensetzt. Der Stream
		// nimmt davon 60, mehr schaffen die Decoder im Browser nicht ohne Stau. Messwerte: docs/messung.md.
		Screens: Screens{Mode: "auto", Max: 2, Refresh: 120, Framerate: 60, Idle: 15, HiDPI: true, MaxPixels: 2560 * 1440},
	}
}

// Load liest path; fehlt die Datei, gelten die Standardwerte.
// Relative Pfade werden relativ zum Verzeichnis der Konfigurationsdatei aufgelöst.
func Load(path string) (Config, error) {
	cfg := Default()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return cfg, err
	}
	if err == nil {
		if err := yaml.Unmarshal(b, &cfg); err != nil {
			return cfg, fmt.Errorf("%s: %w", path, err)
		}
	}
	base := filepath.Dir(path)
	abs := func(p string) string {
		if p == "" || filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(base, p)
	}
	cfg.DataDir = abs(cfg.DataDir)
	cfg.TLS.Cert = abs(cfg.TLS.Cert)
	cfg.TLS.Key = abs(cfg.TLS.Key)
	return cfg, cfg.Validate()
}

func (c Config) Validate() error {
	for _, s := range c.TrustedProxies {
		if _, err := parseProxy(s); err != nil {
			return fmt.Errorf("trusted_proxies: %q ist weder Adresse noch Netz", s)
		}
	}
	switch c.TLS.Mode {
	case "self", "off":
	case "file":
		if c.TLS.Cert == "" || c.TLS.Key == "" {
			return fmt.Errorf("tls.mode=file braucht tls.cert und tls.key")
		}
	default:
		return fmt.Errorf("tls.mode %q unbekannt (self|file|off)", c.TLS.Mode)
	}
	if c.Capture.Framerate < 1 || c.Capture.Framerate > 240 {
		return fmt.Errorf("capture.framerate %d ungültig", c.Capture.Framerate)
	}
	if (c.Capture.Width == 0) != (c.Capture.Height == 0) {
		return fmt.Errorf("capture.width und capture.height nur gemeinsam setzen")
	}
	switch c.Screens.Mode {
	case "auto", "physical", "virtual":
	default:
		return fmt.Errorf("screens.mode %q unbekannt (auto|physical|virtual)", c.Screens.Mode)
	}
	if c.Screens.Max < 1 || c.Screens.Max > 4 {
		return fmt.Errorf("screens.max %d ungültig (1-4)", c.Screens.Max)
	}
	if c.Screens.Refresh < 24 || c.Screens.Refresh > 240 {
		return fmt.Errorf("screens.refresh %d ungültig", c.Screens.Refresh)
	}
	if c.Screens.Framerate < 1 || c.Screens.Framerate > 240 {
		return fmt.Errorf("screens.framerate %d ungültig", c.Screens.Framerate)
	}
	switch c.Encoder.Chroma {
	case "auto", "420", "444":
	default:
		return fmt.Errorf("encoder.chroma %q unbekannt (auto|420)", c.Encoder.Chroma)
	}
	if c.Encoder.GOP < 1 {
		return fmt.Errorf("encoder.gop muss >= 1 sein")
	}
	return nil
}

// Proxies liefert TrustedProxies als Netze (von Validate geprüft).
func (c Config) Proxies() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range c.TrustedProxies {
		if p, err := parseProxy(s); err == nil {
			out = append(out, p)
		}
	}
	return out
}

func parseProxy(s string) (netip.Prefix, error) {
	if ip, err := netip.ParseAddr(s); err == nil {
		return netip.PrefixFrom(ip, ip.BitLen()), nil
	}
	return netip.ParsePrefix(s)
}
