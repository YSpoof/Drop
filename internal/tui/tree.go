// Package tui holds the interactive screens of the CLI.
package tui

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The folder tree of a list is built from the relative paths of its items. A
// level is the path of a folder, and "" is the top. Paths have / separators and
// no empty segment.

// Item is a file shown in a folder tree.
type Item struct {
	ID   string
	Path string
	Size int64
}

// RowKind says what a row of a folder tree stands for.
type RowKind int

// The kinds of row, in the order a level shows them.
const (
	// RowUp is the ".." row, which leads to the level above.
	RowUp RowKind = iota
	RowFolder
	RowFile
)

// Row is one line of a level of a folder tree.
type Row struct {
	Kind RowKind
	Name string
	// Path is the path of the file or folder, and for RowUp the level above.
	Path string
	// ID is the identifier of the item of a file.
	ID string
	// Size is the size of a file, or of everything below a folder.
	Size int64
	// Items are the identifiers of all items below a folder, at any depth, in
	// the order given.
	Items []string
}

// Rows returns the rows of one level: ".." below the top, then the folders,
// then the files, each sorted by name without regard to case. A file and a
// folder of the same name have a row each.
func Rows(items []Item, level string) []Row {
	prefix := ""
	if level != "" {
		prefix = level + "/"
	}
	var folders, files []Row
	folderAt := map[string]int{}
	for _, item := range items {
		rest, below := strings.CutPrefix(item.Path, prefix)
		if !below {
			continue
		}
		name, _, deeper := strings.Cut(rest, "/")
		if !deeper {
			files = append(files, Row{Kind: RowFile, Name: name, Path: item.Path, ID: item.ID, Size: item.Size})
			continue
		}
		i, known := folderAt[name]
		if !known {
			i = len(folders)
			folderAt[name] = i
			folders = append(folders, Row{Kind: RowFolder, Name: name, Path: prefix + name})
		}
		folders[i].Size += item.Size
		folders[i].Items = append(folders[i].Items, item.ID)
	}
	slices.SortStableFunc(folders, compareNames)
	slices.SortStableFunc(files, compareNames)

	var rows []Row
	if level != "" {
		rows = []Row{{Kind: RowUp, Name: "..", Path: LevelOf(level)}}
	}
	return append(append(rows, folders...), files...)
}

// compareNames orders rows by name without regard to case, and names that
// differ only in case by their bytes.
func compareNames(a, b Row) int {
	x, y := a.Name, b.Name
	// strings.ToLower would allocate at every comparison of a large level.
	for x != "" && y != "" {
		r, n := utf8.DecodeRuneInString(x)
		s, m := utf8.DecodeRuneInString(y)
		if c := cmp.Compare(unicode.ToLower(r), unicode.ToLower(s)); c != 0 {
			return c
		}
		x, y = x[n:], y[m:]
	}
	return cmp.Or(cmp.Compare(len(x), len(y)), strings.Compare(a.Name, b.Name))
}

// LevelOf returns the level that shows the row of a path: the path of the
// folder that holds it.
func LevelOf(path string) string {
	return path[:max(strings.LastIndexByte(path, '/'), 0)]
}

// NearestLevel returns level when an item is below it, and otherwise the closest
// level above it that has one, or the top.
func NearestLevel(items []Item, level string) string {
	for level != "" && !slices.ContainsFunc(items, func(item Item) bool {
		return strings.HasPrefix(item.Path, level+"/")
	}) {
		level = LevelOf(level)
	}
	return level
}
