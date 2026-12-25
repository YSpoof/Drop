package transfer

import (
	"encoding/json/v2"
	"errors"
	"maps"
	"strings"
	"testing"
)

type object = map[string]any

// with returns a copy of o with one field set, or removed when value is absent.
func with(o object, name string, value any) object {
	o = maps.Clone(o)
	if value == absent {
		delete(o, name)
	} else {
		o[name] = value
	}
	return o
}

var absent = new(int)

func decodeObject(t *testing.T, o object) error {
	t.Helper()
	data, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	m, err := Decode(data)
	if err != nil && (!errors.Is(err, ErrInvalidMessage) || m != nil) {
		t.Fatalf("Decode(%s) = %#v, %v", data, m, err)
	}
	return err
}

// TestFieldRules changes one field of a valid message at a time. Every field
// but the optional stream of a fail must be there and not be null.
func TestFieldRules(t *testing.T) {
	const tooBig = int64(maxInteger) + 1
	badIDs := []any{"", testID[1:], testID + "0", strings.ToUpper(testID), "g" + testID[1:], 1}
	badCounts := []any{-1, tooBig, 1.5, "1"}
	badStreams := []any{0, -1, int64(1) << 32, "1"}
	head := strings.Repeat("0a", 32)

	hello := object{"type": "hello", "v": 2, "deviceId": "d", "sessionId": testID}
	file := object{"type": "offer", "kind": "file", "id": testID, "name": "a", "size": 1, "mtime": 1, "head": head}
	text := object{"type": "offer", "kind": "text", "id": testID, "text": "a"}
	item := object{"id": testID, "offset": 0, "stream": 1}
	fail := object{"type": "fail", "id": testID, "reason": "read", "stream": 1}
	byID := func(kind string) object { return object{"type": kind, "id": testID} }

	tests := []struct {
		name string
		// message is valid; each field below is set to each value in turn.
		message object
		bad     map[string][]any
		good    map[string][]any
	}{
		{
			name:    "hello",
			message: hello,
			bad: map[string][]any{
				"v":         {"2", 2.5},
				"deviceId":  {"", "a b", strings.Repeat("a", 65), 1},
				"sessionId": badIDs,
			},
			good: map[string][]any{"deviceId": {strings.Repeat("a", 64)}},
		},
		{
			name:    "file offer",
			message: file,
			bad: map[string][]any{
				"kind":  {"folder", "", 1},
				"id":    badIDs,
				"name":  {1},
				"size":  badCounts,
				"mtime": {tooBig, -tooBig, 1.5, "1"},
				"head":  {"", head[2:], head + "0a", strings.ToUpper(head), testID},
			},
			good: map[string][]any{
				"name":  {"", strings.Repeat("a", 1025), "../x"},
				"size":  {0, int64(maxInteger)},
				"mtime": {0, -1, int64(maxInteger), -int64(maxInteger)},
			},
		},
		{
			name:    "text offer",
			message: text,
			bad: map[string][]any{
				"id":   badIDs,
				"text": {"", strings.Repeat("a", MaxTextSize+1), strings.Repeat("é", MaxTextSize/2+1), 1},
			},
			good: map[string][]any{"text": {strings.Repeat("a", MaxTextSize)}},
		},
		{
			name:    "pull",
			message: object{"type": "pull", "items": []any{item}},
			bad: map[string][]any{
				"items": {object{}, []any{nil}, []any{1}, []any{item, with(item, "stream", 0)}},
			},
		},
		{name: "credit", message: object{"type": "credit", "bytes": 1}, bad: map[string][]any{"bytes": badCounts}},
		{name: "withdraw", message: byID("withdraw"), bad: map[string][]any{"id": badIDs}},
		{name: "ack", message: byID("ack"), bad: map[string][]any{"id": badIDs}},
		{name: "stop", message: byID("stop"), bad: map[string][]any{"id": badIDs}},
		{name: "decline", message: byID("decline"), bad: map[string][]any{"id": badIDs}},
		{
			name:    "fail",
			message: fail,
			bad:     map[string][]any{"id": badIDs, "reason": {1}, "stream": append(badStreams, nil)},
			good:    map[string][]any{"reason": {"", "other"}, "stream": {absent, int64(1)<<32 - 1}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := decodeObject(t, tt.message); err != nil {
				t.Fatalf("base message: %v", err)
			}
			for name := range tt.message {
				if name == "type" || tt.name == "fail" && name == "stream" {
					continue
				}
				for _, value := range []any{absent, nil} {
					if decodeObject(t, with(tt.message, name, value)) == nil {
						t.Errorf("%s absent or null is accepted", name)
					}
				}
			}
			for name, values := range tt.bad {
				for _, value := range values {
					if decodeObject(t, with(tt.message, name, value)) == nil {
						t.Errorf("%s = %v is accepted", name, value)
					}
				}
			}
			for name, values := range tt.good {
				for _, value := range values {
					if err := decodeObject(t, with(tt.message, name, value)); err != nil {
						t.Errorf("%s = %v: %v", name, value, err)
					}
				}
			}
		})
	}

	t.Run("pull item", func(t *testing.T) {
		pull := func(item object) object { return object{"type": "pull", "items": []any{item}} }
		for name, values := range map[string][]any{"id": badIDs, "offset": badCounts, "stream": badStreams} {
			for _, value := range append(values, absent, nil) {
				if decodeObject(t, pull(with(item, name, value))) == nil {
					t.Errorf("%s = %v is accepted", name, value)
				}
			}
		}
		if err := decodeObject(t, pull(with(with(item, "offset", int64(maxInteger)), "stream", int64(1)<<32-1))); err != nil {
			t.Errorf("largest values: %v", err)
		}
	})
}

func TestCleanText(t *testing.T) {
	const text = "a\x00\x08\x0b\x1f\x7f\u0085\u009fb\t\r\n é\u202e"
	if got, want := CleanText(text), "ab\t\r\n é\u202e"; got != want {
		t.Errorf("CleanText = %q, want %q", got, want)
	}
}
