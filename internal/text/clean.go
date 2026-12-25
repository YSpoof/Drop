package text

import (
	"strings"
	"unicode"
)

// Clean makes text that comes from a peer or from the file system safe to show
// on one line: it removes all control characters, so no escape sequence or line
// break survives, and the characters that change the writing direction. The
// rest of an escape sequence stays as plain text. Invalid UTF-8 becomes U+FFFD.
func Clean(s string) string {
	return strings.Map(func(r rune) rune {
		if hidden(r) {
			return -1
		}
		return r
	}, s)
}

// CleanBlock is Clean for a text of several lines. It keeps the line breaks,
// written as "\n" also for "\r\n" and "\r", and turns each tab into a space.
func CleanBlock(s string) string {
	// afterCR is set after a carriage return, whose line feed adds nothing.
	afterCR := false
	return strings.Map(func(r rune) rune {
		skip := afterCR && r == '\n'
		afterCR = r == '\r'
		switch {
		case skip:
			return -1
		case r == '\n' || r == '\r' || r == '\u2028' || r == '\u2029':
			return '\n'
		case r == '\t':
			return ' '
		case hidden(r):
			return -1
		}
		return r
	}, s)
}

// hidden reports whether r is never shown: the control characters C0, DEL and
// C1, the line and paragraph separators, and the bidirectional controls, which
// are the marks, embeddings, overrides and isolates. Joiners are not among them.
func hidden(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) ||
		r == '\u2028' || r == '\u2029'
}
