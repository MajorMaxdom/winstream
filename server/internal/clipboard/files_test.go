package clipboard

import (
	"slices"
	"testing"
)

func TestDrop(t *testing.T) {
	want := []string{`C:\a b\Übung €.txt`, `C:\x\😀.png`}
	b := encodeDrop(want)
	got, err := decodeDrop(b)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("%q %v", got, err)
	}
	for n := range len(b) {
		_, _ = decodeDrop(b[:n]) // darf nur nicht abstürzen
	}
	if _, err := decodeDrop(make([]byte, 22)); err == nil {
		t.Error("ANSI/leer: kein Fehler")
	}
}
