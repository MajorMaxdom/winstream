package clipboard

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func testPNG(t testing.TB, w, h int) ([]byte, *image.NRGBA) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.NRGBA{uint8(x * 40), uint8(y * 60), uint8(x + y), 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes(), img
}

func samePixels(t testing.TB, b []byte, want image.Image) {
	t.Helper()
	got, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if got.Bounds().Size() != want.Bounds().Size() {
		t.Fatalf("Größe %v statt %v", got.Bounds(), want.Bounds())
	}
	for y := range want.Bounds().Dy() {
		for x := range want.Bounds().Dx() {
			r, g, b, a := got.At(x, y).RGBA()
			r2, g2, b2, a2 := want.At(x, y).RGBA()
			if r != r2 || g != g2 || b != b2 || a != a2 {
				t.Fatalf("Pixel %d,%d: %v statt %v", x, y, got.At(x, y), want.At(x, y))
			}
		}
	}
}

func TestDIBRoundTrip(t *testing.T) {
	p, img := testPNG(t, 5, 3)
	d, err := pngToDIB(p)
	if err != nil {
		t.Fatal(err)
	}
	back, err := dibToPNG(d)
	if err != nil {
		t.Fatal(err)
	}
	samePixels(t, back, img)
}

func TestDIB24BottomUp(t *testing.T) {
	// 1×2, 24 Bit: untere Zeile blau, obere rot; Zeilen auf 4 Bytes aufgefüllt
	b := make([]byte, 40, 48)
	binary.LittleEndian.PutUint32(b[0:], 40)
	binary.LittleEndian.PutUint32(b[4:], 1)
	binary.LittleEndian.PutUint32(b[8:], 2)
	binary.LittleEndian.PutUint16(b[14:], 24)
	b = append(b, 255, 0, 0, 0, 0, 0, 255, 0)
	p, err := dibToPNG(b)
	if err != nil {
		t.Fatal(err)
	}
	want := image.NewNRGBA(image.Rect(0, 0, 1, 2))
	want.Set(0, 0, color.NRGBA{255, 0, 0, 255})
	want.Set(0, 1, color.NRGBA{0, 0, 255, 255})
	samePixels(t, p, want)
}

func TestBadImages(t *testing.T) {
	p, _ := testPNG(t, 4, 4)
	d, _ := pngToDIB(p)
	for n := range len(d) {
		if _, err := dibToPNG(d[:n]); err == nil {
			t.Fatalf("abgeschnitten auf %d: kein Fehler", n)
		}
	}
	huge := bytes.Clone(d)
	binary.LittleEndian.PutUint32(huge[4:], 0x7fffffff)
	binary.LittleEndian.PutUint32(huge[8:], 0x80000000)
	if _, err := dibToPNG(huge); err == nil {
		t.Error("riesige Maße: kein Fehler")
	}
	if _, err := pngToDIB(p[:30]); err == nil {
		t.Error("kaputtes PNG: kein Fehler")
	}
}
