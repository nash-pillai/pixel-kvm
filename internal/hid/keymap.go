package hid

// USB HID Keyboard modifier bitmasks (byte 0 of the 8-byte boot keyboard report).
const (
	ModLeftCtrl   byte = 1 << 0
	ModLeftShift  byte = 1 << 1
	ModLeftAlt    byte = 1 << 2
	ModLeftMeta   byte = 1 << 3
	ModRightCtrl  byte = 1 << 4
	ModRightShift byte = 1 << 5
	ModRightAlt   byte = 1 << 6
	ModRightMeta  byte = 1 << 7
)

// USB HID Mouse button bitmasks (byte 0 of the 4-byte relative mouse report).
const (
	MouseButtonLeft   byte = 1 << 0
	MouseButtonRight  byte = 1 << 1
	MouseButtonMiddle byte = 1 << 2
)

// ModifierBit maps a browser KeyboardEvent.code (or alias) to its modifier bitmask.
var ModifierBit = map[string]byte{
	"ControlLeft":  ModLeftCtrl,
	"ShiftLeft":    ModLeftShift,
	"AltLeft":      ModLeftAlt,
	"MetaLeft":     ModLeftMeta,
	"ControlRight": ModRightCtrl,
	"ShiftRight":   ModRightShift,
	"AltRight":     ModRightAlt,
	"MetaRight":    ModRightMeta,
	// Convenient short aliases
	"Ctrl":  ModLeftCtrl,
	"Shift": ModLeftShift,
	"Alt":   ModLeftAlt,
	"Meta":  ModLeftMeta,
}

// CodeToUsage maps W3C KeyboardEvent.code names (and short hotkey names) to
// USB HID Keyboard/Keypad Page (0x07) usage IDs.
var CodeToUsage = map[string]byte{
	// Letters
	"KeyA": 0x04, "KeyB": 0x05, "KeyC": 0x06, "KeyD": 0x07,
	"KeyE": 0x08, "KeyF": 0x09, "KeyG": 0x0A, "KeyH": 0x0B,
	"KeyI": 0x0C, "KeyJ": 0x0D, "KeyK": 0x0E, "KeyL": 0x0F,
	"KeyM": 0x10, "KeyN": 0x11, "KeyO": 0x12, "KeyP": 0x13,
	"KeyQ": 0x14, "KeyR": 0x15, "KeyS": 0x16, "KeyT": 0x17,
	"KeyU": 0x18, "KeyV": 0x19, "KeyW": 0x1A, "KeyX": 0x1B,
	"KeyY": 0x1C, "KeyZ": 0x1D,

	// Number row
	"Digit1": 0x1E, "Digit2": 0x1F, "Digit3": 0x20, "Digit4": 0x21,
	"Digit5": 0x22, "Digit6": 0x23, "Digit7": 0x24, "Digit8": 0x25,
	"Digit9": 0x26, "Digit0": 0x27,

	// Control / editing / whitespace
	"Enter":        0x28,
	"Escape":       0x29,
	"Esc":          0x29,
	"Backspace":    0x2A,
	"Tab":          0x2B,
	"Space":        0x2C,
	"Minus":        0x2D,
	"Equal":        0x2E,
	"BracketLeft":  0x2F,
	"BracketRight": 0x30,
	"Backslash":    0x31,
	"Semicolon":    0x33,
	"Quote":        0x34,
	"Backquote":    0x35,
	"Comma":        0x36,
	"Period":       0x37,
	"Slash":        0x38,
	"CapsLock":     0x39,

	// Function keys (BIOS/UEFI critical)
	"F1":  0x3A, "F2": 0x3B, "F3": 0x3C, "F4": 0x3D,
	"F5":  0x3E, "F6": 0x3F, "F7": 0x40, "F8": 0x41,
	"F9":  0x42, "F10": 0x43, "F11": 0x44, "F12": 0x45,

	// Navigation & system
	"PrintScreen": 0x46,
	"ScrollLock":  0x47,
	"Pause":       0x48,
	"Insert":      0x49,
	"Home":        0x4A,
	"PageUp":      0x4B,
	"Delete":      0x4C,
	"Del":         0x4C,
	"End":         0x4D,
	"PageDown":    0x4E,
	"ArrowRight":  0x4F,
	"ArrowLeft":   0x50,
	"ArrowDown":   0x51,
	"ArrowUp":     0x52,

	// Numpad
	"NumLock":        0x53,
	"NumpadDivide":   0x54,
	"NumpadMultiply": 0x55,
	"NumpadSubtract": 0x56,
	"NumpadAdd":      0x57,
	"NumpadEnter":    0x58,
	"Numpad1":        0x59,
	"Numpad2":        0x5A,
	"Numpad3":        0x5B,
	"Numpad4":        0x5C,
	"Numpad5":        0x5D,
	"Numpad6":        0x5E,
	"Numpad7":        0x5F,
	"Numpad8":        0x60,
	"Numpad9":        0x61,
	"Numpad0":        0x62,
	"NumpadDecimal":  0x63,
	"ContextMenu":    0x65,
}

// KeyStroke represents a single US-QWERTY HID keycode plus modifier mask.
type KeyStroke struct {
	Modifier byte
	Usage    byte
}

// ASCIIToKeyStroke maps printable US-ASCII characters (plus \n, \r, \t) to their
// exact USB HID keycode + shift modifier.
var ASCIIToKeyStroke = map[rune]KeyStroke{
	// Lowercase letters
	'a': {0, 0x04}, 'b': {0, 0x05}, 'c': {0, 0x06}, 'd': {0, 0x07},
	'e': {0, 0x08}, 'f': {0, 0x09}, 'g': {0, 0x0A}, 'h': {0, 0x0B},
	'i': {0, 0x0C}, 'j': {0, 0x0D}, 'k': {0, 0x0E}, 'l': {0, 0x0F},
	'm': {0, 0x10}, 'n': {0, 0x11}, 'o': {0, 0x12}, 'p': {0, 0x13},
	'q': {0, 0x14}, 'r': {0, 0x15}, 's': {0, 0x16}, 't': {0, 0x17},
	'u': {0, 0x18}, 'v': {0, 0x19}, 'w': {0, 0x1A}, 'x': {0, 0x1B},
	'y': {0, 0x1C}, 'z': {0, 0x1D},

	// Uppercase letters
	'A': {ModLeftShift, 0x04}, 'B': {ModLeftShift, 0x05}, 'C': {ModLeftShift, 0x06}, 'D': {ModLeftShift, 0x07},
	'E': {ModLeftShift, 0x08}, 'F': {ModLeftShift, 0x09}, 'G': {ModLeftShift, 0x0A}, 'H': {ModLeftShift, 0x0B},
	'I': {ModLeftShift, 0x0C}, 'J': {ModLeftShift, 0x0D}, 'K': {ModLeftShift, 0x0E}, 'L': {ModLeftShift, 0x0F},
	'M': {ModLeftShift, 0x10}, 'N': {ModLeftShift, 0x11}, 'O': {ModLeftShift, 0x12}, 'P': {ModLeftShift, 0x13},
	'Q': {ModLeftShift, 0x14}, 'R': {ModLeftShift, 0x15}, 'S': {ModLeftShift, 0x16}, 'T': {ModLeftShift, 0x17},
	'U': {ModLeftShift, 0x18}, 'V': {ModLeftShift, 0x19}, 'W': {ModLeftShift, 0x1A}, 'X': {ModLeftShift, 0x1B},
	'Y': {ModLeftShift, 0x1C}, 'Z': {ModLeftShift, 0x1D},

	// Digits
	'1': {0, 0x1E}, '2': {0, 0x1F}, '3': {0, 0x20}, '4': {0, 0x21}, '5': {0, 0x22},
	'6': {0, 0x23}, '7': {0, 0x24}, '8': {0, 0x25}, '9': {0, 0x26}, '0': {0, 0x27},

	// Shifted digits
	'!': {ModLeftShift, 0x1E}, '@': {ModLeftShift, 0x1F}, '#': {ModLeftShift, 0x20},
	'$': {ModLeftShift, 0x21}, '%': {ModLeftShift, 0x22}, '^': {ModLeftShift, 0x23},
	'&': {ModLeftShift, 0x24}, '*': {ModLeftShift, 0x25}, '(': {ModLeftShift, 0x26},
	')': {ModLeftShift, 0x27},

	// Whitespace / control
	'\n': {0, 0x28},
	'\r': {0, 0x28},
	'\t': {0, 0x2B},
	' ':  {0, 0x2C},

	// Punctuation & symbols (unshifted)
	'-':  {0, 0x2D},
	'=':  {0, 0x2E},
	'[':  {0, 0x2F},
	']':  {0, 0x30},
	'\\': {0, 0x31},
	';':  {0, 0x33},
	'\'': {0, 0x34},
	'`':  {0, 0x35},
	',':  {0, 0x36},
	'.':  {0, 0x37},
	'/':  {0, 0x38},

	// Punctuation & symbols (shifted)
	'_': {ModLeftShift, 0x2D},
	'+': {ModLeftShift, 0x2E},
	'{': {ModLeftShift, 0x2F},
	'}': {ModLeftShift, 0x30},
	'|': {ModLeftShift, 0x31},
	':': {ModLeftShift, 0x33},
	'"': {ModLeftShift, 0x34},
	'~': {ModLeftShift, 0x35},
	'<': {ModLeftShift, 0x36},
	'>': {ModLeftShift, 0x37},
	'?': {ModLeftShift, 0x38},
}

// KeyStrokeToASCII reverses a single KeyStroke (modifier + usage) back to its US-ASCII rune.
// Useful for diagnostics and verification testing.
func KeyStrokeToASCII(modifier, usage byte) (rune, bool) {
	shifted := (modifier & (ModLeftShift | ModRightShift)) != 0
	for r, ks := range ASCIIToKeyStroke {
		if r == '\r' {
			continue
		}
		ksShifted := (ks.Modifier & ModLeftShift) != 0
		if ks.Usage == usage && ksShifted == shifted {
			return r, true
		}
	}
	return 0, false
}
