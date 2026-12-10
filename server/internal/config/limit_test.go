package config

import "testing"

func TestLimitFPS(t *testing.T) {
	for _, c := range []struct {
		rate string
		fps  int
		want string
		out  int
	}{{"40M", 30, "10000k", 30}, {"8000k", 60, "4000k", 60}, {"40M", 0, "40M", 120}, {"40M", 240, "40M", 120}} {
		var k Config
		k.Capture.Framerate, k.Encoder.Bitrate = 120, c.rate
		k.LimitFPS(c.fps)
		if k.Encoder.Bitrate != c.want || k.Capture.Framerate != c.out {
			t.Errorf("%+v: %s @%d", c, k.Encoder.Bitrate, k.Capture.Framerate)
		}
	}
}

func TestSetBitrate(t *testing.T) {
	c := Default()
	c.SetBitrate(0)
	if c.Encoder.Bitrate != Default().Encoder.Bitrate {
		t.Error("0 must not change anything")
	}
	c.SetBitrate(20)
	if c.Encoder.Bitrate != "20M" || c.Encoder.Bufsize != "5000k" {
		t.Error(c.Encoder.Bitrate, c.Encoder.Bufsize)
	}
}
