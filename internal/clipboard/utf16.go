//go:build linux || windows

package clipboard

import (
	"encoding/binary"
	"unicode/utf16"
)

// utf16LE returns s in UTF-16 with the low byte first and without a byte order
// mark.
func utf16LE(s string) []byte {
	var out []byte
	for _, unit := range utf16.Encode([]rune(s)) {
		out = binary.LittleEndian.AppendUint16(out, unit)
	}
	return out
}
