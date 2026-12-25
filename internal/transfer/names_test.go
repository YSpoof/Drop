package transfer

import (
	"encoding/json/v2"
	"errors"
	"os"
	"slices"
	"testing"
)

// The cases of names.json cover the requirements "Rejected names" and "Cleaned
// names". The browser client is checked against the same file.
func TestCleanName(t *testing.T) {
	data, err := os.ReadFile("testdata/names.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name     string `json:"name"`
		Clean    string `json:"clean"`
		Rejected bool   `json:"rejected"`
		Rule     string `json:"rule"`
	}
	if err := json.Unmarshal(data, &cases, json.RejectUnknownMembers(true)); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("names.json holds no case")
	}
	for _, c := range cases {
		t.Run(c.Rule, func(t *testing.T) {
			if c.Rejected == (c.Clean != "") {
				t.Fatalf("case %q needs either clean or rejected", c.Name)
			}
			got, ok := CleanName(c.Name)
			if ok == c.Rejected || got != c.Clean {
				t.Errorf("CleanName(%q) = %q, %v, want %q, %v", c.Name, got, ok, c.Clean, !c.Rejected)
			}
		})
	}
}

// JSON text cannot hold invalid UTF-8, so this case is not in names.json.
func TestCleanNameInvalidUTF8(t *testing.T) {
	if got, ok := CleanName("a\xff.txt"); ok {
		t.Errorf("CleanName = %q, true, want a rejection", got)
	}
}

func TestFreeName(t *testing.T) {
	tests := []struct {
		name  string
		in    string
		taken []string
		want  string
	}{
		{"no collision", "photo.jpg", nil, "photo.jpg"},
		{"one collision", "photo.jpg", []string{"photo.jpg"}, "photo (1).jpg"},
		{"scenario Name taken", "photo.jpg", []string{"photo.jpg", "photo (1).jpg"}, "photo (2).jpg"},
		{"first gap", "a.txt", []string{"a.txt", "a (2).txt"}, "a (1).txt"},
		{
			"many collisions", "a.txt",
			[]string{
				"a.txt", "a (1).txt", "a (2).txt", "a (3).txt", "a (4).txt", "a (5).txt",
				"a (6).txt", "a (7).txt", "a (8).txt", "a (9).txt",
			},
			"a (10).txt",
		},
		{"counter in the received name", "a (1).txt", []string{"a (1).txt"}, "a (1) (1).txt"},
		{"no extension", "README", []string{"README"}, "README (1)"},
		{"several dots", "backup.tar.gz", []string{"backup.tar.gz"}, "backup.tar (1).gz"},
		{"subdirectory", "photos/2026/a.jpg", []string{"photos/2026/a.jpg"}, "photos/2026/a (1).jpg"},
		{"dot in the directory only", "v1.2/notes", []string{"v1.2/notes"}, "v1.2/notes (1)"},
		{"starts with a dot", "project/.gitignore", []string{"project/.gitignore"}, "project/.gitignore (1)"},
		{"starts with a dot and has an extension", "p/.env.local", []string{"p/.env.local"}, "p/.env (1).local"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := FreeName(tt.in, func(candidate string) (bool, error) {
				return slices.Contains(tt.taken, candidate), nil
			})
			if err != nil || got != tt.want {
				t.Errorf("FreeName(%q) = %q, %v, want %q", tt.in, got, err, tt.want)
			}
		})
	}
}

func TestFreeNameError(t *testing.T) {
	fail := errors.New("stat failed")
	asked := 0
	got, err := FreeName("a.txt", func(string) (bool, error) {
		asked++
		return true, fail
	})
	if got != "" || !errors.Is(err, fail) || asked != 1 {
		t.Errorf("FreeName = %q, %v after %d questions", got, err, asked)
	}
}
