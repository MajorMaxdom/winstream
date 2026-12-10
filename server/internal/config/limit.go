package config

import (
	"fmt"
	"strconv"
	"strings"
)

// LimitFPS lowers the frame rate to fps (0 = unchanged). The bitrate sinks in proportion, because FFmpeg spreads
// it over the configured frame rate: the budget per picture stays the same.
func (c *Config) LimitFPS(fps int) {
	if fps <= 0 || fps >= c.Capture.Framerate {
		return
	}
	c.Encoder.Bitrate = scaleRate(c.Encoder.Bitrate, float64(fps)/float64(c.Capture.Framerate))
	c.Capture.Framerate = fps
}

// SetBitrate limits the bitrate to mbit (0 = unchanged). The buffer stays at a quarter of a second as by default.
func (c *Config) SetBitrate(mbit int) {
	if mbit <= 0 {
		return
	}
	c.Encoder.Bitrate = fmt.Sprintf("%dM", mbit)
	c.Encoder.Bufsize = fmt.Sprintf("%dk", mbit*250)
}

// Throttle lowers bitrate and buffer to percent. The smaller buffer also keeps the keyframes small.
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
