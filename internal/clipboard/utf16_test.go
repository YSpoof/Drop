package clipboard

import (
	"bytes"
	"testing"
)

func TestUTF16LE(t *testing.T) {
	tests := []struct {
		name, in string
		want     []byte
	}{
		{"empty", "", nil},
		{"ASCII", "A1", []byte{'A', 0, '1', 0}},
		{"accented", "Olá", []byte{'O', 0, 'l', 0, 0xe1, 0}},
		{"surrogate pair", "🎁", []byte{0x3c, 0xd8, 0x81, 0xdf}},
		{"line break unchanged", "a\n", []byte{'a', 0, '\n', 0}},
	}
	for _, tt := range tests {
		if got := utf16LE(tt.in); !bytes.Equal(got, tt.want) {
			t.Errorf("%s: utf16LE(%q) = % x, want % x", tt.name, tt.in, got, tt.want)
		}
	}
}
