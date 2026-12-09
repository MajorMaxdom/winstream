package input

import "testing"

func TestKeymap(t *testing.T) {
	cases := map[string]Key{
		"KeyA":          {Scan: 0x1E},
		"Quote":         {Scan: 0x28},                 // Ä
		"Minus":         {Scan: 0x0C},                 // ß
		"IntlBackslash": {Scan: 0x56},                 // <>|
		"AltRight":      {Scan: 0x38, Extended: true}, // AltGr
		"Delete":        {Scan: 0x53, Extended: true},
		"NumpadEnter":   {Scan: 0x1C, Extended: true},
		"Pause":         {VK: 0x13},
	}
	for code, want := range cases {
		got, ok := Lookup(code)
		if !ok || got != want {
			t.Errorf("%s: got %+v %v, want %+v", code, got, ok, want)
		}
	}
	if _, ok := Lookup("Unidentified"); ok {
		t.Error("unbekannte Taste darf nicht gefunden werden")
	}
	// Kein Scancode darf doppelt (gleiche Erweiterung) vergeben sein, außer den OS*-Aliasen.
	seen := map[Key]string{}
	for code, k := range keymap {
		if code == "OSLeft" || code == "OSRight" {
			continue
		}
		if prev, dup := seen[k]; dup {
			t.Errorf("%s und %s teilen %+v", code, prev, k)
		}
		seen[k] = code
	}
}
