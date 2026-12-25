package text

import (
	"encoding/json/v2"
	"maps"
	"os"
	"slices"
	"testing"
	"time"
)

// TestSharedFormats checks format.go against the values that format.js of the
// web app is tested with too, so that the two cannot drift apart.
func TestSharedFormats(t *testing.T) {
	formats := map[string]func(args []float64) string{
		"size": func(a []float64) string { return Size(int64(a[0])) },
		"sizeProgress": func(a []float64) string {
			return SizeProgress(int64(a[0]), int64(a[1]))
		},
		"speed": func(a []float64) string { return Speed(a[0]) },
		"remaining": func(a []float64) string {
			return Remaining(time.Duration(a[0] * float64(time.Second)))
		},
		"files": func(a []float64) string { return Files(int64(a[0])) },
		"items": func(a []float64) string { return Items(int(a[0])) },
	}

	data, err := os.ReadFile("testdata/format.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases map[string][]struct {
		Args []float64 `json:"args"`
		Text string    `json:"text"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	got, want := slices.Sorted(maps.Keys(cases)), slices.Sorted(maps.Keys(formats))
	if !slices.Equal(got, want) {
		t.Fatalf("format.json has cases for %v, want %v", got, want)
	}
	for name, format := range formats {
		if len(cases[name]) == 0 {
			t.Errorf("%s has no case", name)
		}
		for _, c := range cases[name] {
			if got := format(c.Args); got != c.Text {
				t.Errorf("%s%v = %q, want %q", name, c.Args, got, c.Text)
			}
		}
	}
}
