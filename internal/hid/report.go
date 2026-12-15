package hid

// KeyboardReport is an 8-byte USB HID Boot Protocol keyboard report:
//
//	[0]: modifier bitmask
//	[1]: reserved (0x00)
//	[2..7]: up to 6 simultaneous HID key usage IDs (6KRO)
type KeyboardReport [8]byte

// ZeroKeyboardReport is the all-zero key-release report.
var ZeroKeyboardReport = KeyboardReport{}

// BuildKeyboardReport constructs an 8-byte boot keyboard report from a modifier
// bitmask and up to 6 key usage IDs (extra keys beyond 6 are truncated per 6KRO).
func BuildKeyboardReport(modifiers byte, keys []byte) KeyboardReport {
	var r KeyboardReport
	r[0] = modifiers
	r[1] = 0x00
	n := len(keys)
	if n > 6 {
		n = 6
	}
	for i := 0; i < n; i++ {
		r[2+i] = keys[i]
	}
	return r
}

// MouseReport is a 4-byte USB HID relative mouse report:
//
//	[0]: button bitmask (bit0=Left, bit1=Right, bit2=Middle)
//	[1]: signed relative X delta (-127..127)
//	[2]: signed relative Y delta (-127..127)
//	[3]: signed relative Wheel delta (-127..127)
type MouseReport [4]byte

// ZeroMouseReport is the all-zero mouse-release report.
var ZeroMouseReport = MouseReport{}

// ClampInt8 clamps an integer into the HID relative axis range [-127, 127].
func ClampInt8(v int) int8 {
	if v > 127 {
		return 127
	}
	if v < -127 {
		return -127
	}
	return int8(v)
}

// BuildMouseReport constructs a 4-byte relative mouse report with clamped deltas.
func BuildMouseReport(buttons byte, dx, dy, wheel int) MouseReport {
	return MouseReport{
		buttons & 0x07,
		byte(ClampInt8(dx)),
		byte(ClampInt8(dy)),
		byte(ClampInt8(wheel)),
	}
}
