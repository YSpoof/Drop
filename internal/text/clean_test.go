package text

import (
	"strings"
	"testing"
)

func TestClean(t *testing.T) {
	for _, c := range []struct {
		name, in, line, block string
	}{
		{"plain", "Olá, João.txt", "Olá, João.txt", "Olá, João.txt"},
		{"CJK and emoji", "漢字 👩‍👩‍👧 🏳️‍🌈", "漢字 👩‍👩‍👧 🏳️‍🌈", "漢字 👩‍👩‍👧 🏳️‍🌈"},
		{"joiners", "a\u200cb\u200dc", "a\u200cb\u200dc", "a\u200cb\u200dc"},
		{"CSI", "a\x1b[2Jb", "a[2Jb", "a[2Jb"},
		{"OSC with BEL", "a\x1b]0;x\x07b", "a]0;xb", "a]0;xb"},
		{"OSC with ST", "a\x1b]52;c;eA==\x1b\\b", `a]52;c;eA==\b`, `a]52;c;eA==\b`},
		{"C0 and DEL", "a\x00\x08\x0b\x0c\x7fb", "ab", "ab"},
		{"C1", "a\u0080\u0085\u009b2J\u009db", "a2Jb", "a2Jb"},
		{"raw C1 byte", "a\x9bb", "a\ufffdb", "a\ufffdb"},
		{"override", "a\u202efdp.exe", "afdp.exe", "afdp.exe"},
		{"embeddings", "\u202a\u202b\u202c\u202d\u202e", "", ""},
		{"isolates", "\u2066\u2067\u2068\u2069", "", ""},
		{"marks", "a\u200e\u200f\u061cb", "ab", "ab"},
		{"line breaks", "a\nb\r\nc\rd", "abcd", "a\nb\nc\nd"},
		{"empty lines", "a\r\n\r\nb\r\rc\n\nd", "abcd", "a\n\nb\n\nc\n\nd"},
		{"control after CR", "a\r\x00\nb", "ab", "a\n\nb"},
		{"separators", "a\u2028b\u2029c", "abc", "a\nb\nc"},
		{"tabs", "a\tb\t\tc", "abc", "a b  c"},
		{"empty", "", "", ""},
	} {
		check(t, c.name+": Clean", Clean(c.in), c.line)
		check(t, c.name+": CleanBlock", CleanBlock(c.in), c.block)
	}
}

func TestCleanLargeInput(t *testing.T) {
	const piece = "é\x1b[31m\r\n\u202e"
	n := (1<<20)/len(piece) + 1
	in := strings.Repeat(piece, n)
	if Clean(in) != strings.Repeat("é[31m", n) {
		t.Error("Clean changed a large input wrongly")
	}
	if CleanBlock(in) != strings.Repeat("é[31m\n", n) {
		t.Error("CleanBlock changed a large input wrongly")
	}
}

func BenchmarkCleanBlock(b *testing.B) {
	in := strings.Repeat("é\x1b[31m\r\n", (1<<20)/8)
	b.SetBytes(int64(len(in)))
	for b.Loop() {
		CleanBlock(in)
	}
}
