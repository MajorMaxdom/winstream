package screens

import (
	"testing"

	"winstream/server/internal/config"
)

func TestTargetZoom(t *testing.T) {
	m := &Manager{}
	m.cfg.Screens = config.Screens{HiDPI: true, MaxPixels: 2560 * 1440}
	for _, c := range []struct {
		w, h          int
		dpr           float64
		zoom          int
		pw, ph, scale int
	}{
		{2560, 1334, 1, 0, 2560, 1334, 100},
		{2560, 1334, 1, 100, 2560, 1334, 100},
		{2560, 1334, 1, 125, 2560, 1334, 125}, // gleiche Pixel, größere Inhalte
		{2560, 1334, 1, 200, 2560, 1334, 200},
		{1280, 720, 2, 75, 2560, 1440, 150}, // Retina: kleinere Inhalte ohne mehr Pixel
		{1200, 600, 1, 75, 1600, 800, 100},  // sonst mehr Pixel rendern
	} {
		w, h, s := m.target(c.w, c.h, c.dpr, c.zoom)
		if w != c.pw || h != c.ph || s != c.scale {
			t.Errorf("%dx%d@%v zoom %d: %dx%d %d %%, erwartet %dx%d %d %%", c.w, c.h, c.dpr, c.zoom, w, h, s, c.pw, c.ph, c.scale)
		}
	}
}
