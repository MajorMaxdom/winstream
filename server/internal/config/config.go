// Package config loads the winstream configuration from a YAML file.
package config

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Listen  string `yaml:"listen"`
	DataDir string `yaml:"data_dir"`
	FFmpeg  string `yaml:"ffmpeg"`
	TLS     TLS    `yaml:"tls"`
	// LockAfter: minutes without anybody until the monitors show the Windows sign-in, 0 = never.
	LockAfter int `yaml:"lock_after"`
	// TrustedProxies: addresses or networks (CIDR) of the reverse proxies whose X-Forwarded-For is trusted.
	TrustedProxies []string `yaml:"trusted_proxies"`
	Capture        Capture  `yaml:"capture"`
	Encoder        Encoder  `yaml:"encoder"`
	Screens        Screens  `yaml:"screens"`
	// Apps are the programs the start page offers (Appstream). AppMax limits how many are streamed at the same time.
	Apps   []App `yaml:"apps"`
	AppMax int   `yaml:"app_max"`
}

type Screens struct {
	// Mode when connecting: "auto" (physical monitors on → stream these, otherwise virtual ones in window size),
	// "physical" or "virtual".
	Mode string `yaml:"mode"`
	// Max is the number of screens that can run in their own browser windows at the same time.
	Max int `yaml:"max"`
	// Refresh is the refresh rate of virtual monitors.
	Refresh int `yaml:"refresh"`
	// Framerate is the frame rate of the stream (at most capture.framerate).
	Framerate int `yaml:"framerate"`
	// Idle: how long (seconds) a virtual monitor stays after disconnecting (reloading the page).
	Idle int `yaml:"idle"`
	// HiDPI: resolution in display pixels of the client (Retina, phone) instead of CSS pixels, with matching Windows scaling.
	HiDPI bool `yaml:"hidpi"`
	// MaxPixels limits the resolution of virtual monitors (width × height), for example 3686400 = 2560×1440.
	MaxPixels int `yaml:"max_pixels"`
}

// App is a program that can be streamed on its own.
type App struct {
	Name string   `yaml:"name"`
	Path string   `yaml:"path"`
	Args []string `yaml:"args"`
	Dir  string   `yaml:"dir"` // working folder, optional
}

type TLS struct {
	// Mode: "self" (self-signed, created automatically), "file" (cert/key) or "off" (HTTP, for example behind Caddy).
	Mode string `yaml:"mode"`
	Cert string `yaml:"cert"`
	Key  string `yaml:"key"`
}

type Capture struct {
	// Adapter is the DXGI adapter index; -1 = find the first NVIDIA GPU automatically.
	Adapter   int  `yaml:"adapter"`
	Output    int  `yaml:"output"`
	Framerate int  `yaml:"framerate"`
	Width     int  `yaml:"width"`  // 0 = native resolution
	Height    int  `yaml:"height"` // 0 = native resolution
	DrawMouse bool `yaml:"draw_mouse"`
	// DupFrames: ddagrab repeats pictures to keep the frame rate. false = only output real changes.
	DupFrames bool `yaml:"dup_frames"`
	// Small shrinks the picture to two thirds (control on a slow network, not a setting).
	Small bool `yaml:"-"`
	// Region captures only a part of the output, in pixels relative to its top left corner (a program without the
	// taskbar). Zero size = the whole output.
	Region Region `yaml:"-"`
}

// Region is a rectangle on a monitor.
type Region struct{ X, Y, W, H int }

type Encoder struct {
	Preset string `yaml:"preset"`
	Tune   string `yaml:"tune"`
	RC     string `yaml:"rc"`
	// Chroma: "auto" = full colour resolution (4:4:4) if every browser on the screen can decode it; "420" = never.
	// capture.Args only knows "444", everything else is 4:2:0.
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
		// 120 Hz with repeated pictures. At 60 Hz the sampling beat against the monitor's rate (59.95 Hz), and ~9 frames
		// per second arrived one picture period too late. Without repeating there were hardly any packets for a still
		// picture: the client's Wi-Fi then goes into power saving, and a decoder that holds back one picture only
		// shows it with the next one. With VBR unchanged pictures cost next to nothing.
		// Measurements: CHANGELOG 0.2.2 and 0.2.3.
		Capture: Capture{Adapter: -1, Output: 0, Framerate: 120, DrawMouse: true, DupFrames: true},
		// NVENC spreads the budget over the nominal frame rate (120): 40M nominal is ~42 KB per frame, in practice at
		// most ~20-25 Mbit/s, much less for a still picture (VBR).
		Encoder: Encoder{Preset: "p1", Tune: "ull", RC: "vbr", Chroma: "auto", Bitrate: "40M", Bufsize: "5M", GOP: 600},
		// Virtual monitors: 120 Hz saves about 11 ms compared to 60 Hz because Windows composes new pictures earlier. The
		// stream takes 60 of them, decoders in browsers cannot do more without a backlog. Measurements: docs/measurements.md.
		Screens: Screens{Mode: "auto", Max: 2, Refresh: 120, Framerate: 60, Idle: 15, HiDPI: true, MaxPixels: 2560 * 1440},
		AppMax:  3,
	}
}

// Load reads path; if the file is missing, the defaults apply.
// Relative paths are resolved relative to the folder of the configuration file.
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
			return fmt.Errorf("trusted_proxies: %q is neither an address nor a network", s)
		}
	}
	if c.LockAfter < 0 {
		return fmt.Errorf("lock_after %d is invalid", c.LockAfter)
	}
	switch c.TLS.Mode {
	case "self", "off":
	case "file":
		if c.TLS.Cert == "" || c.TLS.Key == "" {
			return fmt.Errorf("tls.mode=file needs tls.cert and tls.key")
		}
	default:
		return fmt.Errorf("tls.mode %q unknown (self|file|off)", c.TLS.Mode)
	}
	if c.Capture.Framerate < 1 || c.Capture.Framerate > 240 {
		return fmt.Errorf("capture.framerate %d is invalid", c.Capture.Framerate)
	}
	if (c.Capture.Width == 0) != (c.Capture.Height == 0) {
		return fmt.Errorf("capture.width and capture.height have to be set together")
	}
	switch c.Screens.Mode {
	case "auto", "physical", "virtual":
	default:
		return fmt.Errorf("screens.mode %q unknown (auto|physical|virtual)", c.Screens.Mode)
	}
	if c.Screens.Max < 1 || c.Screens.Max > 4 {
		return fmt.Errorf("screens.max %d is invalid (1-4)", c.Screens.Max)
	}
	if c.Screens.Refresh < 24 || c.Screens.Refresh > 240 {
		return fmt.Errorf("screens.refresh %d is invalid", c.Screens.Refresh)
	}
	if c.Screens.Framerate < 1 || c.Screens.Framerate > 240 {
		return fmt.Errorf("screens.framerate %d is invalid", c.Screens.Framerate)
	}
	if c.AppMax < 0 || c.AppMax > 4 {
		return fmt.Errorf("app_max %d is invalid (0-4)", c.AppMax)
	}
	seen := map[string]bool{}
	for i, a := range c.Apps {
		if strings.TrimSpace(a.Name) == "" || strings.TrimSpace(a.Path) == "" {
			return fmt.Errorf("apps[%d]: name and path are needed", i)
		}
		if seen[strings.ToLower(a.Name)] {
			return fmt.Errorf("apps: the name %q is there twice", a.Name)
		}
		seen[strings.ToLower(a.Name)] = true
	}
	switch c.Encoder.Chroma {
	case "auto", "420", "444":
	default:
		return fmt.Errorf("encoder.chroma %q unknown (auto|420)", c.Encoder.Chroma)
	}
	if c.Encoder.GOP < 1 {
		return fmt.Errorf("encoder.gop must be >= 1")
	}
	return nil
}

// Proxies returns TrustedProxies as networks (checked by Validate).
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
