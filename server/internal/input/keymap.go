// Package input setzt Browser-Eingaben per SendInput in Maus- und Tastaturereignisse um.
package input

// Key beschreibt eine Taste als Scancode (Set 1). Tasten ohne sinnvollen Scancode (Pause) laufen über VK.
type Key struct {
	Scan     uint16
	Extended bool
	VK       uint16
}

// keymap ordnet KeyboardEvent.code (physische Tastenposition) Scancodes zu.
// Weil Scancodes übertragen werden, gilt das Tastaturlayout des Servers (de-DE): Umlaute, AltGr und
// Tottasten funktionieren, wenn der Client ebenfalls ein deutsches Layout hat.
var keymap = map[string]Key{
	"Escape": {Scan: 0x01},
	"Digit1": {Scan: 0x02}, "Digit2": {Scan: 0x03}, "Digit3": {Scan: 0x04}, "Digit4": {Scan: 0x05},
	"Digit5": {Scan: 0x06}, "Digit6": {Scan: 0x07}, "Digit7": {Scan: 0x08}, "Digit8": {Scan: 0x09},
	"Digit9": {Scan: 0x0A}, "Digit0": {Scan: 0x0B},
	"Minus": {Scan: 0x0C}, "Equal": {Scan: 0x0D}, "Backspace": {Scan: 0x0E}, "Tab": {Scan: 0x0F},
	"KeyQ": {Scan: 0x10}, "KeyW": {Scan: 0x11}, "KeyE": {Scan: 0x12}, "KeyR": {Scan: 0x13},
	"KeyT": {Scan: 0x14}, "KeyY": {Scan: 0x15}, "KeyU": {Scan: 0x16}, "KeyI": {Scan: 0x17},
	"KeyO": {Scan: 0x18}, "KeyP": {Scan: 0x19},
	"BracketLeft": {Scan: 0x1A}, "BracketRight": {Scan: 0x1B}, "Enter": {Scan: 0x1C},
	"ControlLeft": {Scan: 0x1D},
	"KeyA":        {Scan: 0x1E}, "KeyS": {Scan: 0x1F}, "KeyD": {Scan: 0x20}, "KeyF": {Scan: 0x21},
	"KeyG": {Scan: 0x22}, "KeyH": {Scan: 0x23}, "KeyJ": {Scan: 0x24}, "KeyK": {Scan: 0x25},
	"KeyL":      {Scan: 0x26},
	"Semicolon": {Scan: 0x27}, "Quote": {Scan: 0x28}, "Backquote": {Scan: 0x29},
	"ShiftLeft": {Scan: 0x2A}, "Backslash": {Scan: 0x2B},
	"KeyZ": {Scan: 0x2C}, "KeyX": {Scan: 0x2D}, "KeyC": {Scan: 0x2E}, "KeyV": {Scan: 0x2F},
	"KeyB": {Scan: 0x30}, "KeyN": {Scan: 0x31}, "KeyM": {Scan: 0x32},
	"Comma": {Scan: 0x33}, "Period": {Scan: 0x34}, "Slash": {Scan: 0x35}, "ShiftRight": {Scan: 0x36},
	"NumpadMultiply": {Scan: 0x37}, "AltLeft": {Scan: 0x38}, "Space": {Scan: 0x39}, "CapsLock": {Scan: 0x3A},
	"F1": {Scan: 0x3B}, "F2": {Scan: 0x3C}, "F3": {Scan: 0x3D}, "F4": {Scan: 0x3E}, "F5": {Scan: 0x3F},
	"F6": {Scan: 0x40}, "F7": {Scan: 0x41}, "F8": {Scan: 0x42}, "F9": {Scan: 0x43}, "F10": {Scan: 0x44},
	"NumLock": {Scan: 0x45, Extended: true}, "ScrollLock": {Scan: 0x46},
	"Numpad7": {Scan: 0x47}, "Numpad8": {Scan: 0x48}, "Numpad9": {Scan: 0x49}, "NumpadSubtract": {Scan: 0x4A},
	"Numpad4": {Scan: 0x4B}, "Numpad5": {Scan: 0x4C}, "Numpad6": {Scan: 0x4D}, "NumpadAdd": {Scan: 0x4E},
	"Numpad1": {Scan: 0x4F}, "Numpad2": {Scan: 0x50}, "Numpad3": {Scan: 0x51},
	"Numpad0": {Scan: 0x52}, "NumpadDecimal": {Scan: 0x53},
	"IntlBackslash": {Scan: 0x56}, // Taste <>| auf deutschen Tastaturen
	"F11":           {Scan: 0x57}, "F12": {Scan: 0x58}, "NumpadEqual": {Scan: 0x59},
	"F13": {Scan: 0x64}, "F14": {Scan: 0x65}, "F15": {Scan: 0x66}, "F16": {Scan: 0x67},
	"F17": {Scan: 0x68}, "F18": {Scan: 0x69}, "F19": {Scan: 0x6A}, "F20": {Scan: 0x6B},
	"F21": {Scan: 0x6C}, "F22": {Scan: 0x6D}, "F23": {Scan: 0x6E}, "F24": {Scan: 0x76},
	"KanaMode": {Scan: 0x70}, "IntlRo": {Scan: 0x73}, "Convert": {Scan: 0x79}, "NonConvert": {Scan: 0x7B},
	"IntlYen": {Scan: 0x7D}, "NumpadComma": {Scan: 0x7E},

	// Erweiterte Tasten (E0-Präfix)
	"NumpadEnter": {Scan: 0x1C, Extended: true}, "ControlRight": {Scan: 0x1D, Extended: true},
	"NumpadDivide": {Scan: 0x35, Extended: true}, "PrintScreen": {Scan: 0x37, Extended: true},
	"AltRight": {Scan: 0x38, Extended: true}, // AltGr bei deutschem Layout
	"Home":     {Scan: 0x47, Extended: true}, "ArrowUp": {Scan: 0x48, Extended: true},
	"PageUp": {Scan: 0x49, Extended: true}, "ArrowLeft": {Scan: 0x4B, Extended: true},
	"ArrowRight": {Scan: 0x4D, Extended: true}, "End": {Scan: 0x4F, Extended: true},
	"ArrowDown": {Scan: 0x50, Extended: true}, "PageDown": {Scan: 0x51, Extended: true},
	"Insert": {Scan: 0x52, Extended: true}, "Delete": {Scan: 0x53, Extended: true},
	"MetaLeft": {Scan: 0x5B, Extended: true}, "MetaRight": {Scan: 0x5C, Extended: true},
	"OSLeft": {Scan: 0x5B, Extended: true}, "OSRight": {Scan: 0x5C, Extended: true},
	"ContextMenu":     {Scan: 0x5D, Extended: true},
	"AudioVolumeMute": {Scan: 0x20, Extended: true}, "AudioVolumeDown": {Scan: 0x2E, Extended: true},
	"AudioVolumeUp": {Scan: 0x30, Extended: true}, "MediaTrackNext": {Scan: 0x19, Extended: true},
	"MediaTrackPrevious": {Scan: 0x10, Extended: true}, "MediaStop": {Scan: 0x24, Extended: true},
	"MediaPlayPause": {Scan: 0x22, Extended: true},

	// Pause erzeugt die Sequenz E1 1D 45 und ist per Scancode nicht abbildbar.
	"Pause": {VK: 0x13},
}

// Lookup liefert die Taste zu einem KeyboardEvent.code.
func Lookup(code string) (Key, bool) {
	k, ok := keymap[code]
	return k, ok
}
