package rtc

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"
)

// canonical returns a form that is equal for messages with the same meaning. A
// usernameFragment of null means the same as an absent one.
func canonical(t *testing.T, data jsontext.Value) string {
	t.Helper()
	c := data.Clone()
	if err := c.Canonicalize(); err != nil {
		t.Fatal(err)
	}
	return strings.Replace(string(c), `,"usernameFragment":null`, "", 1)
}

func TestSignalsRoundTrip(t *testing.T) {
	data, err := os.ReadFile("testdata/signals.json")
	if err != nil {
		t.Fatal(err)
	}
	var examples map[string]jsontext.Value
	if err := json.Unmarshal(data, &examples); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"offer", "answer", "candidate", "candidateNullFragment", "candidateWithoutFragment"} {
		if _, ok := examples[name]; !ok {
			t.Errorf("no example named %q", name)
		}
	}
	for name, example := range examples {
		t.Run(name, func(t *testing.T) {
			n, err := Decode(example)
			if err != nil {
				t.Fatal(err)
			}
			if n.LinkID() != "00000000000000aa" {
				t.Errorf("link = %q", n.LinkID())
			}
			encoded, err := Encode(n)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := canonical(t, encoded), canonical(t, example); got != want {
				t.Errorf("encoded again:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestDecodeRejects(t *testing.T) {
	tests := []struct {
		name string
		data string
		want error
	}{
		{"not JSON", `{`, ErrInvalidNegotiation},
		{"not an object", `[]`, ErrInvalidNegotiation},
		{"unknown type", `{"type":"somethingNew","link":"00000000000000aa"}`, ErrUnknownNegotiation},
		{"no type", `{"link":"00000000000000aa"}`, ErrUnknownNegotiation},
		{"no description", `{"type":"description","link":"00000000000000aa"}`, ErrInvalidNegotiation},
		{"description type", `{"type":"description","link":"00000000000000aa","description":{"type":"pranswer","sdp":"v=0"}}`, ErrInvalidNegotiation},
		{"unknown description type", `{"type":"description","link":"00000000000000aa","description":{"type":"x","sdp":"v=0"}}`, ErrInvalidNegotiation},
		{"empty sdp", `{"type":"description","link":"00000000000000aa","description":{"type":"offer","sdp":""}}`, ErrInvalidNegotiation},
		{"no link", `{"type":"candidate","candidate":{"candidate":"candidate:1"}}`, ErrInvalidNegotiation},
		{"link is a number", `{"type":"candidate","link":1,"candidate":{"candidate":"candidate:1"}}`, ErrInvalidNegotiation},
		{"short link", `{"type":"candidate","link":"aa","candidate":{"candidate":"candidate:1"}}`, ErrInvalidNegotiation},
		{"uppercase link", `{"type":"candidate","link":"00000000000000AA","candidate":{"candidate":"candidate:1"}}`, ErrInvalidNegotiation},
		{"end of candidates", `{"type":"candidate","link":"00000000000000aa","candidate":{"candidate":""}}`, ErrInvalidNegotiation},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Decode(jsontext.Value(tt.data)); !errors.Is(err, tt.want) {
				t.Errorf("Decode = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestNewLinkID(t *testing.T) {
	a, b := NewLinkID(), NewLinkID()
	if !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(a) {
		t.Errorf("NewLinkID = %q", a)
	}
	if a == b {
		t.Errorf("two equal identifiers: %q", a)
	}
}
