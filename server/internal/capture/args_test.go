package capture

import (
	"strings"
	"testing"

	"winstream/server/internal/config"
)

func TestArgsRegion(t *testing.T) {
	c := config.Default()
	c.Capture.Output = 2
	graph := func() string {
		a := Args(c, 0)
		for i, s := range a {
			if s == "-filter_complex" {
				return a[i+1]
			}
		}
		return ""
	}
	if g := graph(); strings.Contains(g, "video_size") {
		t.Errorf("no region wanted: %s", g)
	}
	c.Capture.Region = config.Region{X: 0, Y: 0, W: 1601, H: 853}
	if g := graph(); !strings.Contains(g, "ddagrab=output_idx=2:") || !strings.Contains(g, ":video_size=1600x852:offset_x=0:offset_y=0") {
		t.Errorf("region: %s", g)
	}
}
