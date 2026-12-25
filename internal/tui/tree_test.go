package tui

import (
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"
)

// summary writes rows in short: "name/" for a folder, followed by the items
// below it, and "name#id" for a file.
func summary(rows []Row) []string {
	var out []string
	for _, row := range rows {
		switch row.Kind {
		case RowUp:
			out = append(out, row.Name)
		case RowFolder:
			out = append(out, fmt.Sprintf("%s/%v", row.Name, row.Items))
		case RowFile:
			out = append(out, row.Name+"#"+row.ID)
		}
	}
	return out
}

// The paths of the scenario "Nested offers".
var nested = []Item{
	{ID: "a", Path: "photos/a.jpg", Size: 10},
	{ID: "b", Path: "photos/trip/b.jpg", Size: 200},
}

func TestRows(t *testing.T) {
	tests := []struct {
		name  string
		items []Item
		level string
		want  []string
	}{
		{"empty", nil, "", nil},
		{"top shows only the folder", nested, "", []string{"photos/[a b]"}},
		{"inside a folder", nested, "photos", []string{"..", "trip/[b]", "a.jpg#a"}},
		{"two levels down", nested, "photos/trip", []string{"..", "b.jpg#b"}},
		{"level without items", nested, "music", []string{".."}},
		{
			"level is not a name prefix",
			[]Item{{ID: "1", Path: "photos2/a"}, {ID: "2", Path: "photos/b"}},
			"photos",
			[]string{"..", "b#2"},
		},
		{
			"folders first, each sorted without regard to case",
			[]Item{
				{ID: "1", Path: "b.txt"},
				{ID: "2", Path: "Zoo/x"},
				{ID: "3", Path: "A.txt"},
				{ID: "4", Path: "abc/x"},
				{ID: "5", Path: "Érica"},
				{ID: "6", Path: "ébano"},
				{ID: "7", Path: "a.txt"},
			},
			"",
			[]string{"abc/[4]", "Zoo/[2]", "A.txt#3", "a.txt#7", "b.txt#1", "ébano#6", "Érica#5"},
		},
		{
			"a file and a folder of the same name",
			[]Item{{ID: "1", Path: "docs"}, {ID: "2", Path: "docs/a.txt"}},
			"",
			[]string{"docs/[2]", "docs#1"},
		},
		{
			"two items with the same path",
			[]Item{{ID: "2", Path: "a"}, {ID: "1", Path: "a"}},
			"",
			[]string{"a#2", "a#1"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := summary(Rows(tt.items, tt.level)); !slices.Equal(got, tt.want) {
				t.Errorf("Rows(%q) = %q, want %q", tt.level, got, tt.want)
			}
		})
	}
}

func TestRowFields(t *testing.T) {
	want := []Row{
		{Kind: RowUp, Name: "..", Path: ""},
		{Kind: RowFolder, Name: "trip", Path: "photos/trip", Size: 200, Items: []string{"b"}},
		{Kind: RowFile, Name: "a.jpg", Path: "photos/a.jpg", ID: "a", Size: 10},
	}
	if got := Rows(nested, "photos"); !reflect.DeepEqual(got, want) {
		t.Errorf("Rows = %+v, want %+v", got, want)
	}
	if got := Rows(nested, "")[0].Size; got != 210 {
		t.Errorf("folder size = %d, want the size of everything below it", got)
	}
	if got := Rows(nested, "photos/trip")[0].Path; got != "photos" {
		t.Errorf("path of \"..\" = %q, want photos", got)
	}
}

func TestLevelOf(t *testing.T) {
	for path, want := range map[string]string{
		"":                  "",
		"a.txt":             "",
		"photos/a.jpg":      "photos",
		"photos/trip/b.jpg": "photos/trip",
	} {
		if got := LevelOf(path); got != want {
			t.Errorf("LevelOf(%q) = %q, want %q", path, got, want)
		}
	}
}

// Covers the scenario "Folder becomes empty".
func TestRemovalEmptiesFolder(t *testing.T) {
	tests := []struct {
		name  string
		items []Item
		level string
		want  string
	}{
		{"level still has items", nested, "photos/trip", "photos/trip"},
		{"parent still has items", nested[:1], "photos/trip", "photos"},
		{"nothing left", nil, "photos/trip", ""},
		{"only a file of the same name is left", []Item{{ID: "1", Path: "photos"}}, "photos", ""},
		{"top", nil, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := NearestLevel(tt.items, tt.level); got != tt.want {
				t.Errorf("NearestLevel(%q) = %q, want %q", tt.level, got, tt.want)
			}
		})
	}
	if got := summary(Rows(nested[:1], "")); !slices.Equal(got, []string{"photos/[a]"}) {
		t.Errorf("rows after a removal = %q", got)
	}
}

// many returns 10,000 items: 5,000 files at the top in mixed case and 5,000 in
// 100 folders.
func many() []Item {
	items := make([]Item, 0, 10_000)
	for i := range 5_000 {
		items = append(items,
			Item{ID: strconv.Itoa(2 * i), Path: fmt.Sprintf("IMG_%05d.jpg", (i*7919)%5_000), Size: 1},
			Item{ID: strconv.Itoa(2*i + 1), Path: fmt.Sprintf("Photos/Trip %02d/img_%05d.jpg", i%100, i), Size: 1})
	}
	return items
}

// The bound is generous for a run with the race detector at low priority. The
// screen has 100 milliseconds to react. The fastest of three tries counts,
// because a busy computer can hold up any single one.
func TestRowsOfManyItems(t *testing.T) {
	took := time.Duration(math.MaxInt64)
	for range 3 {
		start := time.Now()
		items := many()
		rows := Rows(items, "")
		took = min(took, time.Since(start))
		if len(rows) != 5_001 || len(rows[0].Items) != 5_000 {
			t.Fatalf("%d rows, %d items below the folder", len(rows), len(rows[0].Items))
		}
	}
	if took > 500*time.Millisecond {
		t.Errorf("building 10,000 items and listing a level took %v", took)
	}
}

func BenchmarkRows(b *testing.B) {
	items := many()
	for b.Loop() {
		Rows(items, "")
	}
}
