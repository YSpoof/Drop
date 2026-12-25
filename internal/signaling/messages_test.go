package signaling

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
)

// wireTypes maps every wire type to its Go type.
var wireTypes = map[string]Message{
	"hello":       Hello{},
	"welcome":     Welcome{},
	"unsupported": Unsupported{},
	"host":        Host{},
	"code":        Code{},
	"hostFailed":  HostFailed{},
	"join":        Join{},
	"joinFailed":  JoinFailed{},
	"paired":      Paired{},
	"signal":      Signal{},
	"leave":       Leave{},
	"unhost":      Unhost{},
	"replaced":    Replaced{},
	"peerLeft":    PeerLeft{},
	"ping":        Ping{},
	"pong":        Pong{},
}

func jsonValue(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("unmarshal %s: %v", data, err)
	}
	return v
}

func TestExamplesRoundTrip(t *testing.T) {
	file, err := os.ReadFile("testdata/messages.json")
	if err != nil {
		t.Fatal(err)
	}
	var examples []struct {
		Name string         `json:"name"`
		JSON jsontext.Value `json:"json"`
	}
	if err := json.Unmarshal(file, &examples); err != nil {
		t.Fatal(err)
	}

	seen := map[string]bool{}
	for _, example := range examples {
		t.Run(example.Name, func(t *testing.T) {
			m, err := Decode(example.JSON)
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			want := jsonValue(t, example.JSON)
			wireType, _ := want["type"].(string)
			seen[wireType] = true
			if got, want := reflect.TypeOf(m), reflect.TypeOf(wireTypes[wireType]); got != want {
				t.Fatalf("decoded %v, want %v", got, want)
			}

			encoded, err := Encode(m)
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			if prefix := `{"type":"` + wireType + `"`; !strings.HasPrefix(string(encoded), prefix) {
				t.Errorf("Encode = %s, want prefix %s", encoded, prefix)
			}
			if got := jsonValue(t, encoded); !reflect.DeepEqual(got, want) {
				t.Errorf("Encode = %s, want %s", encoded, example.JSON)
			}
		})
	}

	for wireType := range wireTypes {
		if !seen[wireType] {
			t.Errorf("testdata has no %q example", wireType)
		}
	}
}

func TestDecodeFields(t *testing.T) {
	tests := []struct {
		name string
		data string
		want Message
	}{
		{
			name: "unknown fields are ignored",
			data: `{"type":"join","code":"4821","extra":{"a":[1]}}`,
			want: Join{Code: "4821"},
		},
		{
			name: "absent optional fields are zero",
			data: `{"type":"host"}`,
			want: Host{},
		},
		{
			name: "type need not come first",
			data: `{"code":"4821","type":"join"}`,
			want: Join{Code: "4821"},
		},
		{
			name: "field names are case sensitive",
			data: `{"type":"join","Code":"4821"}`,
			want: Join{},
		},
		{
			name: "signal without data",
			data: `{"type":"signal"}`,
			want: Signal{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Decode([]byte(tt.data))
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Decode = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestDecodeErrors(t *testing.T) {
	tests := []struct {
		name string
		data string
		want error
	}{
		{"scenario Invalid JSON", `{"type":`, ErrInvalidMessage},
		{"not JSON at all", `hello`, ErrInvalidMessage},
		{"empty", ``, ErrInvalidMessage},
		{"not an object", `["ping"]`, ErrInvalidMessage},
		{"two objects", `{"type":"ping"}{"type":"ping"}`, ErrInvalidMessage},
		{"invalid UTF-8", "{\"type\":\"join\",\"code\":\"\xff\"}", ErrInvalidMessage},
		{"type is not a string", `{"type":2}`, ErrInvalidMessage},
		{"field of the wrong type", `{"type":"join","code":4821}`, ErrInvalidMessage},
		{"scenario Unknown message type", `{"type":"somethingNew"}`, ErrUnknownType},
		{"scenario v1 client", `{"type":"announce"}`, ErrUnknownType},
		{"no type", `{}`, ErrUnknownType},
		{"null", `null`, ErrUnknownType},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := Decode([]byte(tt.data))
			if !errors.Is(err, tt.want) || m != nil {
				t.Errorf("Decode = %#v, %v, want %v", m, err, tt.want)
			}
		})
	}
}

func TestSignalDataIsUnchanged(t *testing.T) {
	const wire = `{"type":"signal","data":{ "b" : 1.50e1, "a":"\u0041<>&", "n": [ ] }}`
	m, err := Decode([]byte(wire))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != wire {
		t.Errorf("Encode = %s, want %s", got, wire)
	}
}

func TestEncodeSignalData(t *testing.T) {
	got, err := Encode(Signal{})
	if err != nil || string(got) != `{"type":"signal","data":null}` {
		t.Errorf("Encode(Signal{}) = %s, %v", got, err)
	}
	if got, err := Encode(Signal{Data: jsontext.Value(`{},"type":"pong"`)}); err == nil {
		t.Errorf("Encode of invalid data = %s, want an error", got)
	}
}
