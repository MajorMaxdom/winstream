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

// Uses the real clipboard, so only on request: WINSTREAM_CLIPBOARD=1. Text is restored.
func TestRoundTrip(t *testing.T) {
	if os.Getenv("WINSTREAM_CLIPBOARD") == "" {
		t.Skip("WINSTREAM_CLIPBOARD not set")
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
	const text = "line 1 äöü€\nline 2 😀\n\tend"
	if err := c.Set(text); err != nil {
		t.Fatal(err)
	}
	select {
	case u := <-got:
		if u.Text != text || !u.Own {
			t.Errorf("%+v", u)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no update")
	}
	big := make([]rune, MaxText+10)
	for i := range big {
		big[i] = 'x'
	}
	if err := c.Set(string(big)); err != nil {
		t.Fatal(err)
	}
	if u := <-got; u.Text != "" {
		t.Errorf("text that is too large was reported: %d", len(u.Text))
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
		t.Errorf("outdated number: %v", err)
	}
}
