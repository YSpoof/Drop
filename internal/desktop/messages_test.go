package desktop

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"drop/internal/rtc"
	"drop/internal/transfer"
)

// examples are the messages of a feed.json.
type examples struct {
	Events   []example `json:"events"`
	Commands []example `json:"commands"`
}

type example struct {
	Name        string         `json:"name"`
	JSON        jsontext.Value `json:"json"`
	BrowserOnly bool           `json:"browserOnly"`
}

func (e example) messageType(t *testing.T) string {
	t.Helper()
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(e.JSON, &head); err != nil {
		t.Fatal(err)
	}
	return head.Type
}

const (
	ownExamples    = "testdata/feed.json"
	sharedExamples = "../web/enginetest/testdata/feed.json"
)

func readExamples(t *testing.T, path string) examples {
	t.Helper()
	data, err := os.ReadFile(filepath.FromSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	var all examples
	if err := json.Unmarshal(data, &all); err != nil {
		t.Fatal(err)
	}
	return all
}

// allEvents has every event that the app can send.
var allEvents = []feedMessage{
	resetEvent{}, resetEndEvent{}, settingsEvent{}, sessionStartedEvent{}, serverEvent{}, codeEvent{},
	joinFailedEvent{}, linkStateEvent{}, sessionEndedEvent{}, ownItemEvent{}, ownStateEvent{},
	ownItemRemovedEvent{}, addedProblemEvent{}, offerReceivedEvent{}, receivedStateEvent{}, offerRemovedEvent{},
	progressEvent{}, transfersEndedEvent{}, commandFailedEvent{}, desktopInfoEvent{}, pageValuesEvent{},
	statsEvent{}, desktopFolderEvent{}, reminderEvent{}, dropResultEvent{}, detachedEvent{}, quittingEvent{},
}

// value parses JSON into maps, lists and simple values.
func value(t *testing.T, data []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("%s: %v", data, err)
	}
	return v
}

func encoded(t *testing.T, m feedMessage) []byte {
	t.Helper()
	data, err := encodeMessage(m)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func wantSameJSON(t *testing.T, got, want []byte) {
	t.Helper()
	if !reflect.DeepEqual(value(t, got), value(t, want)) {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestMessageExamplesOfEvents(t *testing.T) {
	types := map[string]reflect.Type{}
	for _, event := range allEvents {
		types[event.messageType()] = reflect.TypeOf(event)
	}
	seen, onlyInBrowser := map[string]bool{}, map[string]bool{}
	for _, path := range []string{sharedExamples, ownExamples} {
		for _, e := range readExamples(t, path).Events {
			name := e.messageType(t)
			if e.BrowserOnly {
				onlyInBrowser[name] = true
				continue
			}
			seen[name] = true
			t.Run(e.Name, func(t *testing.T) {
				if types[name] == nil {
					t.Fatalf("no event %q", name)
				}
				// Without the type, every field must be one of the Go type.
				var fields map[string]jsontext.Value
				if err := json.Unmarshal(e.JSON, &fields); err != nil {
					t.Fatal(err)
				}
				delete(fields, "type")
				data, err := json.Marshal(fields)
				if err != nil {
					t.Fatal(err)
				}
				event := reflect.New(types[name])
				if err := json.Unmarshal(data, event.Interface(), json.RejectUnknownMembers(true)); err != nil {
					t.Fatal(err)
				}
				wantSameJSON(t, encoded(t, event.Elem().Interface().(feedMessage)), e.JSON)
			})
		}
	}
	for name := range types {
		switch {
		case seen[name]:
		case onlyInBrowser[name]:
			t.Errorf("%s exists only in a browser", name)
		default:
			t.Errorf("no example of the event %q", name)
		}
	}
}

func TestMessageExamplesOfCommands(t *testing.T) {
	for _, path := range []string{sharedExamples, ownExamples} {
		for _, e := range readExamples(t, path).Commands {
			t.Run(e.Name, func(t *testing.T) {
				command, refused := decodeCommand(e.JSON)
				if e.BrowserOnly {
					want := commandFailedEvent{Command: e.messageType(t), Reason: reasonInvalid}
					if refused == nil || *refused != want {
						t.Errorf("got %v and %v, want %v", command, refused, want)
					}
					return
				}
				if refused != nil {
					t.Fatalf("refused: %v", *refused)
				}
				wantSameJSON(t, encoded(t, command), e.JSON)
			})
		}
	}
}

func TestMessageRefusedCommands(t *testing.T) {
	long := func(n int) string { return strings.Repeat("a", n) }
	tests := []struct {
		name, json, command, reason string
	}{
		{"not JSON", `hello`, "", reasonInvalid},
		{"empty", ``, "", reasonInvalid},
		{"list", `[{"type":"host"}]`, "", reasonInvalid},
		{"null", `null`, "", reasonInvalid},
		{"Message without a type", `{"code":"4821"}`, "", reasonInvalid},
		{"type that is a number", `{"type":5}`, "", reasonInvalid},
		{"type that is null", `{"type":null}`, "", reasonInvalid},
		{"empty type", `{"type":""}`, "", reasonInvalid},
		{"two values", `{"type":"host"}{"type":"end"}`, "", reasonInvalid},
		{"unknown type", `{"type":"somethingNew"}`, "somethingNew", reasonInvalid},
		{"type in another case", `{"type":"Host"}`, "Host", reasonInvalid},
		{"event", `{"type":"reset"}`, "reset", reasonInvalid},
		{"Native engine: save", `{"type":"save","ids":["a"]}`, "save", reasonInvalid},

		{"Wrong field", `{"type":"join","code":"48"}`, "join", reasonInvalid},
		{"join without a code", `{"type":"join"}`, "join", reasonInvalid},
		{"join with a number", `{"type":"join","code":4821}`, "join", reasonInvalid},
		{"join with letters", `{"type":"join","code":"48a1"}`, "join", reasonInvalid},

		{"Text too long", `{"type":"addText","text":"` + long(20_000) + `"}`, "addText", reasonText},
		{"one byte too long", `{"type":"addText","text":"` + long(transfer.MaxTextSize+1) + `"}`, "addText", reasonText},
		{"too long in bytes", `{"type":"addText","text":"` + strings.Repeat("é", 8193) + `"}`, "addText", reasonText},
		{"empty text", `{"type":"addText","text":""}`, "addText", reasonText},
		{"only control characters", `{"type":"addText","text":"\u0000\u0007"}`, "addText", reasonText},
		{"addText without a text", `{"type":"addText"}`, "addText", reasonInvalid},
		{"addText with null", `{"type":"addText","text":null}`, "addText", reasonInvalid},

		{"Single identifier", `{"type":"stop","id":"a"}`, "stop", reasonInvalid},
		{"ids is a string", `{"type":"pull","ids":"a"}`, "pull", reasonInvalid},
		{"ids is null", `{"type":"remove","ids":null}`, "remove", reasonInvalid},
		{"number in ids", `{"type":"dismiss","ids":["a",1]}`, "dismiss", reasonInvalid},
		{"null in remove", `{"type":"remove","ids":[null]}`, "remove", reasonInvalid},
		{"null in pull", `{"type":"pull","ids":[null]}`, "pull", reasonInvalid},
		{"null in stop", `{"type":"stop","ids":[null]}`, "stop", reasonInvalid},
		{"null in dismiss", `{"type":"dismiss","ids":["a",null]}`, "dismiss", reasonInvalid},

		{"on is a string", `{"type":"setAutoDownload","on":"true"}`, "setAutoDownload", reasonInvalid},
		{"on is missing", `{"type":"setMenuEntry"}`, "setMenuEntry", reasonInvalid},
		{"name is missing", `{"type":"setName"}`, "setName", reasonInvalid},

		{"dropped without count", `{"type":"dropped","batch":1}`, "dropped", reasonInvalid},
		{"dropped with 501", `{"type":"dropped","batch":1,"count":501}`, "dropped", reasonInvalid},
		{"dropped with -1", `{"type":"dropped","batch":1,"count":-1}`, "dropped", reasonInvalid},
		{"batch is no whole number", `{"type":"dropped","batch":1.5,"count":1}`, "dropped", reasonInvalid},
		{"batch is code", `{"type":"dropped","batch":"alert(1)","count":1}`, "dropped", reasonInvalid},
		{"batch above 53 bits", `{"type":"dropped","batch":9007199254740992,"count":1}`, "dropped", reasonInvalid},
		{"batch below zero", `{"type":"dropped","batch":-1,"count":1}`, "dropped", reasonInvalid},
		{"showInFolder without id", `{"type":"showInFolder"}`, "showInFolder", reasonInvalid},

		{"Address of a file", `{"type":"openLink","url":"file:///usr/bin/xterm"}`, "openLink", reasonInvalid},
		{
			"Mail with an attachment", `{"type":"openLink","url":"mailto:a@example.com?attach=/home/ana/.ssh/id_ed25519"}`,
			"openLink", reasonInvalid,
		},
		{"address too long", `{"type":"openLink","url":"https://a/` + long(maxLink) + `"}`, "openLink", reasonInvalid},

		{"Value too long", `{"type":"setPageValue","key":"a","value":"` + long(2000) + `"}`, "setPageValue", reasonInvalid},
		{"key too long", `{"type":"setPageValue","key":"` + long(65) + `","value":""}`, "setPageValue", reasonInvalid},
		{"value is missing", `{"type":"setPageValue","key":"a"}`, "setPageValue", reasonInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			command, refused := decodeCommand([]byte(tt.json))
			want := commandFailedEvent{Command: tt.command, Reason: tt.reason}
			if command != nil || refused == nil || *refused != want {
				t.Errorf("got %v and %v, want %v", command, refused, want)
			}
		})
	}
}

func TestMessageAcceptedCommands(t *testing.T) {
	tests := []struct {
		name, json string
		want       feedMessage
	}{
		{"unknown field", `{"type":"end","why":[1]}`, endCommand{}},
		{"empty list", `{"type":"pull","ids":[]}`, pullCommand{IDs: []string{}}},
		{"empty string in ids", `{"type":"pull","ids":["a",""]}`, pullCommand{IDs: []string{"a", ""}}},
		{"half a character in ids", `{"type":"remove","ids":["\ud83d"]}`, removeCommand{IDs: []string{"\uFFFD"}}},
		{"empty name", `{"type":"setName","name":""}`, setNameCommand{}},
		{"off", `{"type":"setAutoDownload","on":false}`, setAutoDownloadCommand{}},
		{"half a character", `{"type":"addText","text":"a\ud83d"}`, addTextCommand{Text: "a\uFFFD"}},
		// A path is no command of its own: it is an identifier that names no item.
		{"Compromised page", `{"type":"showInFolder","id":"/home/ana/.ssh/id_ed25519"}`, showInFolderCommand{ID: "/home/ana/.ssh/id_ed25519"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if command, refused := decodeCommand([]byte(tt.json)); refused != nil || !reflect.DeepEqual(command, tt.want) {
				t.Errorf("got %v and %v, want %v", command, refused, tt.want)
			}
		})
	}
	longest := strings.Repeat("a", transfer.MaxTextSize)
	if command, refused := decodeCommand([]byte(`{"type":"addText","text":"` + longest + `\u0000"}`)); refused != nil {
		t.Errorf("the longest text: got %v and %v", command, refused)
	}
}

func TestMessageOfEngineEvents(t *testing.T) {
	tests := []struct {
		name  string
		event any
		want  string
	}{
		{
			"empty file",
			transfer.OwnItem{ID: "a", AddedID: "b", Kind: transfer.KindFile, Name: "c"},
			`{"type":"ownItem","id":"a","addedId":"b","kind":"file","name":"c","size":0}`,
		},
		{
			"own text",
			transfer.OwnItem{ID: "a", AddedID: "b", Kind: transfer.KindText, Text: "Hi"},
			`{"type":"ownItem","id":"a","addedId":"b","kind":"text","text":"Hi"}`,
		},
		{
			"Offer with stored bytes",
			transfer.OfferReceived{ID: "a", Kind: transfer.KindFile, Name: "c", Size: 1 << 30, Held: 300 << 20},
			`{"type":"offerReceived","id":"a","kind":"file","name":"c","size":1073741824,"held":314572800}`,
		},
		{
			"Text arrives",
			transfer.OfferReceived{ID: "a", Kind: transfer.KindText, Text: "Hi"},
			`{"type":"offerReceived","id":"a","kind":"text","text":"Hi"}`,
		},
		{
			"Unknown reason",
			transfer.OwnState{ID: "a", AddedID: "b", State: transfer.StateFailed, Reason: transfer.ReasonUnknown},
			`{"type":"ownState","id":"a","addedId":"b","state":"failed","reason":"unknown"}`,
		},
		{
			"path that is not UTF-8",
			transfer.AddedProblem{AddedID: "b", Path: "/home/ana/\xff.txt", Reason: transfer.ReasonRead},
			`{"type":"addedProblem","addedId":"b","path":"/home/ana/\ufffd.txt","reason":"read"}`,
		},
		{
			"server",
			rtc.Server{State: rtc.ServerConnected, ClientVersion: 7, Version: "server-1"},
			`{"type":"server","state":"connected","version":"server-1","clientVersion":7}`,
		},
		{
			"host away",
			rtc.LinkState{State: rtc.LinkConnecting, Reason: rtc.ReasonAway},
			`{"type":"linkState","state":"connecting","reason":"away"}`,
		},
		{
			"another network",
			rtc.LinkState{State: rtc.LinkConnected, DeviceID: "d", PeerName: "Ana", Peer: transfer.PeerNew},
			`{"type":"linkState","state":"connected","deviceId":"d","peerName":"Ana","lan":false,"peer":"new"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { wantSameJSON(t, encoded(t, feedEvent(tt.event)), []byte(tt.want)) })
	}
	if m := feedEvent(struct{}{}); m != nil {
		t.Errorf("an unknown event became %v", m)
	}
}

func TestMessageSettings(t *testing.T) {
	for name, want := range map[string]string{"": "", " \t ": "", "Ana": "Ana", " Ana ": " Ana "} {
		if got := newSettings(true, name); got != (settingsEvent{AutoDownload: true, Name: want}) {
			t.Errorf("%q became %v", name, got)
		}
	}
}
