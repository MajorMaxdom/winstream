package config

import (
	"fmt"
	"strconv"
	"strings"
)

// LimitFPS senkt die Bildrate auf fps (0 = unverändert). Die Bitrate sinkt im selben Verhältnis, denn FFmpeg
// verteilt sie auf die eingestellte Bildrate: Das Budget pro Bild bleibt damit gleich.
func (c *Config) LimitFPS(fps int) {
	if fps <= 0 || fps >= c.Capture.Framerate {
		return
	}
	c.Encoder.Bitrate = scaleRate(c.Encoder.Bitrate, float64(fps)/float64(c.Capture.Framerate))
	c.Capture.Framerate = fps
}

// SetBitrate begrenzt die Bitrate auf mbit (0 = unverändert). Der Puffer bleibt wie im Standard bei einer Viertelsekunde.
func (c *Config) SetBitrate(mbit int) {
	if mbit <= 0 {
		return
	}
	c.Encoder.Bitrate = fmt.Sprintf("%dM", mbit)
	c.Encoder.Bufsize = fmt.Sprintf("%dk", mbit*250)
}

// Throttle senkt Bitrate und Puffer auf percent Prozent. Der kleinere Puffer hält auch die Keyframes klein.
func (c *Config) Throttle(percent int) {
	if percent <= 0 || percent >= 100 {
		return
	}
	f := float64(percent) / 100
	c.Encoder.Bitrate = scaleRate(c.Encoder.Bitrate, f)
	c.Encoder.Bufsize = scaleRate(c.Encoder.Bufsize, f)
}

func scaleRate(s string, f float64) string {
	unit := 1.0
	num := s
	switch {
	case strings.HasSuffix(s, "M"):
		unit, num = 1e6, strings.TrimSuffix(s, "M")
	case strings.HasSuffix(s, "k"):
		unit, num = 1e3, strings.TrimSuffix(s, "k")
	}
	v, err := strconv.ParseFloat(num, 64)
	if err != nil {
		return s
	}
	return fmt.Sprintf("%.0fk", v*unit*f/1000)
}
