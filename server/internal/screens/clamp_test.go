//go:build windows

package screens

import (
	"math"
	"testing"
)

func TestClampSize(t *testing.T) {
	for _, c := range []struct{ w, h, ww, wh int }{
		{1711, 925, 1710, 924},   // even edge lengths
		{1080, 1920, 1080, 1920}, // portrait unchanged
		{500, 1000, 640, 1280},   // narrow and tall: proportionally taller
		{800, 300, 1280, 480},    // shallow: scaled up proportionally
		{5000, 2000, 3840, 1536}, // too large: scaled down proportionally
	} {
		w, h := clampSize(c.w, c.h)
		if w != c.ww || h != c.wh {
			t.Errorf("clampSize(%d,%d) = %dx%d, want %dx%d", c.w, c.h, w, h, c.ww, c.wh)
		}
		in, out := float64(c.w)/float64(c.h), float64(w)/float64(h)
		if math.Abs(in-out)/in > 0.02 {
			t.Errorf("clampSize(%d,%d): aspect ratio %.3f -> %.3f", c.w, c.h, in, out)
		}
	}
}
