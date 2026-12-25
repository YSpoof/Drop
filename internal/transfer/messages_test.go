package transfer

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const testID = "0cc175b9c0f1b6a831c399e269772661"

// wireMessages holds one value of every message type.
var wireMessages = []Message{
	Hello{V: 2, DeviceID: "b7Qk2-x9_LmZ4pRt", SessionID: testID},
	FileOffer{ID: testID, Name: "a/b.txt", Size: 7, MTime: -1, Head: strings.Repeat("ab", 32)},
	FileOffer{ID: testID, Head: strings.Repeat("0", 64)},
	TextOffer{ID: testID, Text: "hi\r\n\tthere"},
	OffersEnd{},
	Withdraw{ID: testID},
	Pull{Items: []PullItem{{ID: testID, Stream: 1}, {ID: testID, Offset: 5, Stream: 2}}},
	Credit{},
	Credit{Bytes: maxInteger},
	Ack{ID: testID},
	Stop{ID: testID},
	Decline{ID: testID},
	Fail{ID: testID, Reason: ReasonProtocol, Stream: 3},
	Fail{ID: testID, Reason: ReasonName},
	Bye{},
}

type testVectors struct {
	Messages []struct {
		Name string         `json:"name"`
		JSON jsontext.Value `json:"json"`
	} `json:"messages"`
	Frames []struct {
		Name   string `json:"name"`
		Stream uint32 `json:"stream"`
		Hex    string `json:"hex"`
	} `json:"frames"`
}

func readVectors(t *testing.T) testVectors {
	t.Helper()
	file, err := os.ReadFile("testdata/messages.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors testVectors
	if err := json.Unmarshal(file, &vectors, json.RejectUnknownMembers(true)); err != nil {
		t.Fatal(err)
	}
	return vectors
}

func jsonValue(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("unmarshal %s: %v", data, err)
	}
	return v
}

func TestMessagesRoundTrip(t *testing.T) {
	for _, m := range wireMessages {
		t.Run(fmt.Sprintf("%T", m), func(t *testing.T) {
			data, err := Encode(m)
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			if prefix := `{"type":"` + m.messageType() + `"`; !strings.HasPrefix(string(data), prefix) {
				t.Errorf("Encode = %s, want prefix %s", data, prefix)
			}
			got, err := Decode(data)
			if err != nil {
				t.Fatalf("Decode(%s): %v", data, err)
			}
			if !reflect.DeepEqual(got, m) {
				t.Errorf("Decode = %#v, want %#v", got, m)
			}
		})
	}
}

func TestExamplesRoundTrip(t *testing.T) {
	seen := map[reflect.Type]bool{}
	for _, example := range readVectors(t).Messages {
		t.Run(example.Name, func(t *testing.T) {
			m, err := Decode(example.JSON)
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			seen[reflect.TypeOf(m)] = true
			encoded, err := Encode(m)
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			if got, want := jsonValue(t, encoded), jsonValue(t, example.JSON); !reflect.DeepEqual(got, want) {
				t.Errorf("Encode = %s, want %s", encoded, example.JSON)
			}
		})
	}
	for _, m := range wireMessages {
		if !seen[reflect.TypeOf(m)] {
			t.Errorf("testdata has no %T example", m)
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
			"unknown fields are ignored",
			`{"type":"ack","id":"` + testID + `","extra":{"a":[1]},"kind":5,"stream":0}`,
			Ack{ID: testID},
		},
		{
			"unknown fields of a pull item are ignored",
			`{"type":"pull","items":[{"id":"` + testID + `","offset":0,"stream":1,"extra":true}]}`,
			Pull{Items: []PullItem{{ID: testID, Stream: 1}}},
		},
		{"type need not come first", `{"bytes":1,"type":"credit"}`, Credit{Bytes: 1}},
		{"empty pull", `{"type":"pull","items":[]}`, Pull{Items: []PullItem{}}},
		{"newer hello", `{"type":"hello","v":3}`, Hello{V: 3}},
		{
			"unknown fail reason",
			`{"type":"fail","id":"` + testID + `","reason":"melted"}`,
			Fail{ID: testID, Reason: "melted"},
		},
		{
			"rejected name is passed on",
			`{"type":"offer","kind":"file","id":"` + testID + `","name":"","size":0,"mtime":0,"head":"` +
				strings.Repeat("0", 64) + `"}`,
			FileOffer{ID: testID, Head: strings.Repeat("0", 64)},
		},
		{
			"control characters leave the text",
			`{"type":"offer","kind":"text","id":"` + testID + `","text":"a\u001b[2Jb\u0000\u007f\u009b\t\r\n"}`,
			TextOffer{ID: testID, Text: "a[2Jb\t\r\n"},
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
		{"invalid JSON", `{"type":`, ErrInvalidMessage},
		{"not JSON at all", `hello`, ErrInvalidMessage},
		{"empty", ``, ErrInvalidMessage},
		{"not an object", `["bye"]`, ErrInvalidMessage},
		{"two objects", `{"type":"bye"}{"type":"bye"}`, ErrInvalidMessage},
		{"duplicate field", `{"type":"credit","bytes":1,"bytes":2}`, ErrInvalidMessage},
		{"invalid UTF-8", "{\"type\":\"bye\",\"x\":\"\xff\"}", ErrInvalidMessage},
		{"type is not a string", `{"type":2}`, ErrInvalidMessage},
		{"scenario Unknown type", `{"type":"somethingNew"}`, ErrUnknownType},
		{"no type", `{}`, ErrUnknownType},
		{"null", `null`, ErrUnknownType},
		{"field names are case sensitive", `{"type":"credit","Bytes":1}`, ErrInvalidMessage},
		{"scenario Invalid field", `{"type":"credit","bytes":"1"}`, ErrInvalidMessage},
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

func TestDecodeSizeLimit(t *testing.T) {
	message := func(length int) []byte {
		const head, tail = `{"type":"bye","pad":"`, `"}`
		return []byte(head + strings.Repeat("a", length-len(head)-len(tail)) + tail)
	}
	if m, err := Decode(message(65536)); err != nil || m != (Bye{}) {
		t.Errorf("Decode of 65536 bytes = %#v, %v", m, err)
	}
	if m, err := Decode(message(65537)); !errors.Is(err, ErrInvalidMessage) {
		t.Errorf("Decode of 65537 bytes = %#v, %v, want %v", m, err, ErrInvalidMessage)
	}
}

func TestEncodeErrors(t *testing.T) {
	for name, m := range map[string]Message{
		"too long":      TextOffer{ID: testID, Text: strings.Repeat(`"`, MaxControlSize/2)},
		"invalid UTF-8": FileOffer{ID: testID, Name: "\xff"},
	} {
		if data, err := Encode(m); err == nil {
			t.Errorf("%s: Encode = %d bytes, want an error", name, len(data))
		}
	}
}

func TestSplitPull(t *testing.T) {
	items := make([]PullItem, 5000)
	for i := range items {
		items[i] = PullItem{ID: fmt.Sprintf("%032x", i), Offset: maxInteger, Stream: ^uint32(0) - uint32(i)}
	}
	pulls := SplitPull(items)
	if len(pulls) < 2 {
		t.Fatalf("%d messages, want several", len(pulls))
	}
	var got []PullItem
	for _, pull := range pulls {
		data, err := Encode(pull)
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		if len(data) > 65536 {
			t.Fatalf("message of %d bytes", len(data))
		}
		m, err := Decode(data)
		if err != nil {
			t.Fatalf("Decode: %v", err)
		}
		got = append(got, m.(Pull).Items...)
	}
	if !slices.Equal(got, items) {
		t.Error("the items changed or lost their order")
	}
	if _, err := Encode(Pull{Items: items[:maxPullItems+1]}); err == nil {
		t.Errorf("one message holds more than %d items of the longest form", maxPullItems)
	}
	if got := SplitPull(nil); len(got) != 0 {
		t.Errorf("SplitPull(nil) = %v, want no message", got)
	}
}
