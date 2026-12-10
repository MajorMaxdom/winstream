package clipboard

import (
	"os"
	"syscall"
	"testing"
	"time"
)

func TestEncode(t *testing.T) {
	for in, want := range map[string]string{"": "", "a\nb": "a\r\nb", "a\r\nb": "a\r\nb", "ä€😀": "ä€😀", "a\x00b": "ab"} {
		b := encode(in)
		if b[len(b)-1] != 0 || syscall.UTF16ToString(b) != want {
			t.Errorf("%q: %q", in, syscall.UTF16ToString(b))
		}
	}
}

// Benutzt die echte Zwischenablage, deshalb nur auf Wunsch: WINSTREAM_CLIPBOARD=1. Text wird wiederhergestellt.
func TestRoundTrip(t *testing.T) {
	if os.Getenv("WINSTREAM_CLIPBOARD") == "" {
		t.Skip("WINSTREAM_CLIPBOARD nicht gesetzt")
	}
	c, err := Start()
	if err != nil {
		t.Fatal(err)
	}
	old := readText(0)
	defer func() {
		if old != "" {
			_ = c.Set(old)
		}
	}()
	got := make(chan Update, 10)
	cancel := c.Subscribe(func(u Update) { got <- u })
	defer cancel()
	const text = "Zeile 1 äöü€\nZeile 2 😀\n\tEnde"
	if err := c.Set(text); err != nil {
		t.Fatal(err)
	}
	select {
	case u := <-got:
		if u.Text != text || !u.Own {
			t.Errorf("%+v", u)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("keine Meldung")
	}
	big := make([]rune, MaxText+10)
	for i := range big {
		big[i] = 'x'
	}
	if err := c.Set(string(big)); err != nil {
		t.Fatal(err)
	}
	if u := <-got; u.Text != "" {
		t.Errorf("zu großer Text gemeldet: %d", len(u.Text))
	}

	p, img := testPNG(t, 64, 33)
	if err := c.SetImage(p); err != nil {
		t.Fatal(err)
	}
	u := <-got
	if u.Image == 0 || u.Text != "" || !u.Own {
		t.Fatalf("%+v", u)
	}
	b, err := c.Image(u.Image)
	if err != nil {
		t.Fatal(err)
	}
	samePixels(t, b, img)
	dib, err := read(0, cfDIB, 4*maxPixels)
	if err != nil {
		t.Fatal(err)
	}
	if b, err = dibToPNG(dib); err != nil {
		t.Fatal(err)
	}
	samePixels(t, b, img)
	if _, err := c.Image(u.Image + 1); err != ErrImage {
		t.Errorf("veraltete Nummer: %v", err)
	}
}
