// Package transfer moves files and text snippets between two linked devices.
package transfer

import (
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxNameBytes = 1024

var (
	driveSegment = regexp.MustCompile(`^[A-Za-z]:$`)
	// deviceStem matches the part of a name before its first dot when Windows
	// takes it for a device. Windows ignores spaces at its end.
	deviceStem         = regexp.MustCompile(`(?i)^(con|prn|aux|nul|conin\$|conout\$|(com|lpt)[0-9¹²³]) *$`)
	windowsReplacement = strings.NewReplacer(
		"<", "_", ">", "_", ":", "_", `"`, "_", `\`, "_", "|", "_", "?", "_", "*", "_")
)

// CleanName checks a name received from a peer, a relative path with "/"
// separators, and returns the only form of it that may be shown or stored.
// It reports false when the name must be rejected. The result can be longer
// than the longest accepted name, because cleaning may add a "_" to a segment.
func CleanName(name string) (string, bool) {
	if len(name) > maxNameBytes || !utf8.ValidString(name) {
		return "", false
	}
	segments := strings.Split(name, "/")
	if driveSegment.MatchString(segments[0]) {
		return "", false
	}
	for i, segment := range segments {
		switch segment {
		case "", ".", "..":
			return "", false
		}
		segments[i] = cleanSegment(segment, i == 0)
	}
	return strings.Join(segments, "/"), true
}

// cleanSegment applies the cleaning rules to one segment. Their order matters:
// each rule sees what the earlier ones left.
func cleanSegment(s string, first bool) string {
	s = strings.Map(func(r rune) rune {
		// The ranges are the bidirectional embeddings, overrides and isolates.
		if unicode.IsControl(r) || r >= 0x202A && r <= 0x202E || r >= 0x2066 && r <= 0x2069 {
			return -1
		}
		return r
	}, s)
	s = windowsReplacement.Replace(s)
	s = strings.TrimRight(s, ". ")
	if rest, dotted := strings.CutPrefix(s, "."); first && dotted {
		s = "_" + rest
	}
	if s == "" {
		s = "_"
	}
	if stem, _, _ := strings.Cut(s, "."); deviceStem.MatchString(stem) {
		s = "_" + s
	}
	return s
}

// FreeName returns name, a cleaned name, when exists reports that it is free,
// and otherwise the first free name of the form "name (n).ext" in the same
// directory, with n from 1. The extension begins at the last dot of the last
// segment. A last segment without a dot, or with its only dot at its start, has
// no extension, so the counter goes at its end: ".env" becomes ".env (1)",
// while ".env.local" becomes ".env (1).local". FreeName stops at the first
// error of exists and returns it.
func FreeName(name string, exists func(string) (bool, error)) (string, error) {
	dir, file := path.Split(name)
	dot := strings.LastIndexByte(file, '.')
	if dot <= 0 {
		dot = len(file)
	}
	candidate := name
	for n := 1; ; n++ {
		taken, err := exists(candidate)
		if err != nil {
			return "", err
		}
		if !taken {
			return candidate, nil
		}
		candidate = dir + file[:dot] + " (" + strconv.Itoa(n) + ")" + file[dot:]
	}
}
