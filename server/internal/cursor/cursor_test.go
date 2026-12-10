package cursor

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var procLoadCursor = user32.NewProc("LoadCursorW")

func TestRender(t *testing.T) {
	dir := os.Getenv("WINSTREAM_CURSOR_DIR") // Bilder zum Ansehen ablegen
	for name, id := range map[string]uintptr{"pfeil": 32512, "text": 32513, "hand": 32649, "groesse": 32644} {
		h, _, _ := procLoadCursor.Call(0, id)
		last := 0
		for _, dpi := range []uint32{96, 144, 192} {
			s, err := render(h, dpi)
			if err != nil {
				t.Fatal(name, err)
			}
			img, err := png.Decode(bytes.NewReader(s.PNG))
			if err != nil {
				t.Fatal(err)
			}
			visible := 0
			for y := range s.H {
				for x := range s.W {
					if _, _, _, a := img.At(x, y).RGBA(); a > 0x8000 {
						visible++
					}
				}
			}
			t.Logf("%s %d dpi: %dx%d, Spitze %d,%d, %d Bytes, %d Punkte", name, dpi, s.W, s.H, s.X, s.Y, len(s.PNG), visible)
			if visible == 0 || visible > s.W*s.H*9/10 || s.X >= s.W || s.Y >= s.H || s.W < last {
				t.Errorf("%s %d dpi unbrauchbar", name, dpi)
			}
			last = s.W
			if dir != "" {
				_ = os.WriteFile(filepath.Join(dir, name+string(rune('0'+dpi/96))+".png"), s.PNG, 0o644)
			}
		}
	}
}

func TestMonoInvert(t *testing.T) {
	// 3×1: durchsichtig, umkehren, weiß
	px := func(v ...byte) (o []byte) {
		for _, b := range v {
			o = append(o, b, b, b, 0)
		}
		return
	}
	img := mono(append(px(255, 255, 0), px(0, 255, 255)...), 3, 1)
	want := []byte{255, 255, 255, 255, 0, 0, 0, 255, 255, 255, 255, 255}
	if !bytes.Equal(img.Pix, want) {
		t.Errorf("%v", img.Pix)
	}
}

func TestWatcher(t *testing.T) {
	var w Watcher
	got := make(chan Event, 100)
	stop := w.Subscribe(func(e Event) { got <- e })
	select {
	case e := <-got:
		if e.Shape == nil {
			t.Error("erste Meldung ohne Form")
		}
	case <-time.After(2 * time.Second):
		t.Skip("kein Desktop")
	}
	second := make(chan Event, 1)
	stop2 := w.Subscribe(func(e Event) {
		select {
		case second <- e:
		default:
		}
	})
	if e := <-second; e.Shape == nil {
		t.Error("zweiter Zuhörer bekommt die Form nicht sofort")
	}
	stop()
	stop2()
}
