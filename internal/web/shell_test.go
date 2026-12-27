package web

import (
	"strings"
	"testing"

	"drop/internal/text"
	"drop/internal/transfer"
)

// Covers "Code entry": what the field holds after an input.
func TestEnteredCode(t *testing.T) {
	tests := []struct{ name, before, value, want string }{
		{"first digit", "", "4", "4"},
		{"fourth digit", "482", "4821", "4821"},
		{"letter", "4", "4a", "4"},
		{"digits around a letter", "", "4a8", "48"},
		{"deleted digit", "4821", "482", "482"},
		{"emptied", "4", "", ""},
		{"pasted code", "", "4821", "4821"},
		{"pasted code with spaces", "", " 48 21\n", "4821"},
		{"pasted code with a leading zero", "", "0 9 3 7", "0937"},
		{"pasted share link", "", "https://drop.example/?c=4821", "4821"},
		{"share link with a port and digits in the host", "", "http://192.168.0.10:4321/?c=0937", "0937"},
		{"share link in a sentence", "", "Entra aqui: https://drop.example/?c=4821 em 10 minutos", "4821"},
		{"share link with more parameters", "", "https://drop.example/?utm=1&c=4821&x=2", "4821"},
		{"share link pasted after digits", "48", "48https://drop.example/?c=0937", "0937"},
		{"link with a short code", "", "https://drop.example/?c=48", ""},
		{"link with a long code", "", "https://drop.example/?c=48210", ""},
		{"other link", "12", "12https://drop.example/2026", "12"},
		{"phone number", "", "(11) 99812-3344", ""},
		{"digit after a refused code", "7305", "73054", "4"},
		{"code pasted after a refused code", "7305", "73054821", "4821"},
		{"digit before a refused code", "7305", "47305", "7305"},
		{"same code pasted over itself", "7305", "7305", "7305"},
		{"digits of another script", "", "٤٨٢١", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := enteredCode(tt.before, tt.value); got != tt.want {
				t.Errorf("enteredCode(%q, %q) = %q, want %q", tt.before, tt.value, got, tt.want)
			}
		})
	}
}

func TestCodeDigits(t *testing.T) {
	if got := withoutLast("4821") + "," + withoutLast("4") + "," + withoutLast(""); got != "482,," {
		t.Errorf("withoutLast: %q", got)
	}
	if got := digitAt("48", 0) + digitAt("48", 1) + digitAt("48", 2); got != "48" {
		t.Errorf("digitAt: %q", got)
	}
}

func TestFailureOf(t *testing.T) {
	tests := []struct {
		name    string
		session Session
		want    string
	}{
		{"nothing", Session{Screen: "home"}, ""},
		{"unknown code", Session{Screen: "home", Outcome: "joinFailed", Problem: "invalid"}, "invalid"},
		{"no direct path", Session{Screen: "home", Outcome: "unreachable"}, "unreachable"},
		{"countdown", Session{Screen: "home", Outcome: "joinFailed", Problem: "rateLimited", RetryAfter: 3}, "rateLimited"},
		{"countdown after going home", Session{Screen: "home", Problem: "rateLimited", RetryAfter: 3}, "rateLimited"},
		{"countdown over", Session{Screen: "home", Outcome: "joinFailed", Problem: "rateLimited"}, ""},
		{"other screen", Session{Screen: "waiting", Problem: "left"}, ""},
	}
	for _, tt := range tests {
		if got := failureOf(tt.session); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

// Covers "Session ended by the other side" and "Host replaced by a stranger": a
// code that is gone offers no way back, and the sentence stays that of lost.
func TestLostSession(t *testing.T) {
	for _, tt := range []struct {
		name, problem string
		retry         bool
		kept          string
	}{
		{"time limit", "", true, "4821"},
		{"code is gone", "invalid", false, ""},
	} {
		over := Session{Screen: "transfer", Link: "ended", Role: "guest", Code: "4821", Outcome: "lost", Problem: tt.problem}
		if got := canRetry(over); got != tt.retry {
			t.Errorf("%s: canRetry = %v", tt.name, got)
		}
		if got, want := endingText(text.SessionEndings(), over), text.WordsFor(text.SessionEndings(), "lost"); got != want {
			t.Errorf("%s: endingText = %q, want %q", tt.name, got, want)
		}
		home := Session{Screen: "home", Link: "none", Role: "guest", Code: "4821", Outcome: "lost", Problem: tt.problem}
		if got := keptCode(home); got != tt.kept {
			t.Errorf("%s: keptCode = %q, want %q", tt.name, got, tt.kept)
		}
		if got := failureText(text.ConnectFailures(), home); got != text.CodeLapsed {
			t.Errorf("%s: failureText = %q", tt.name, got)
		}
	}
	refused := Session{Screen: "home", Role: "guest", Code: "7305", Outcome: "joinFailed", Problem: "invalid"}
	if got := keptCode(refused); got != "7305" {
		t.Errorf("wrong code: keptCode = %q", got)
	}
}

// Covers the sentence of "Reconnecting" for each engine.
func TestReconnectingText(t *testing.T) {
	lost := Session{Screen: "transfer", Link: "reconnecting"}
	for _, tt := range []struct {
		session Session
		desktop Desktop
		want    string
	}{
		{lost, Desktop{}, text.ConnectionLost + " " + text.DownloadsStopped},
		{lost, Desktop{Window: "app"}, text.ConnectionLost + " " + text.Continues},
		{lost, Desktop{Window: "tab"}, text.ConnectionLost + " " + text.Continues},
		{Session{Screen: "transfer", Link: "connected"}, Desktop{}, ""},
	} {
		if got := reconnectingText(tt.session, tt.desktop); got != tt.want {
			t.Errorf("%+v, %+v: %q, want %q", tt.session, tt.desktop, got, tt.want)
		}
	}
}

// The sheet judges a text as the engine sends it.
func TestCleanText(t *testing.T) {
	body := "\x00a\tb\r\nc\x1f \x7f\u0080\u009f\u00a0ç🌊"
	if got, want := cleanText(body), transfer.CleanText(body); got != want {
		t.Errorf("cleanText = %q, want %q", got, want)
	}
}

func TestLosesTransfers(t *testing.T) {
	for _, tt := range []struct {
		session Session
		want    bool
	}{
		{Session{Screen: "transfer", Link: "connected"}, true},
		{Session{Screen: "transfer", Link: "ended"}, false},
		{Session{Screen: "home"}, false},
	} {
		if got := losesTransfers(tt.session, Counts{Unfinished: 2}); got != tt.want {
			t.Errorf("%+v: %v, want %v", tt.session, got, tt.want)
		}
	}
}

// Covers "Sending a text": the limit counts bytes and is that of the engine.
func TestTextToSend(t *testing.T) {
	if maxText != transfer.MaxTextSize {
		t.Fatalf("the sheet takes %d bytes and the engine %d", maxText, transfer.MaxTextSize)
	}
	longest := strings.Repeat("ã", maxText/2)
	for body, want := range map[string]bool{
		"": false, " \n\t": false, "\u00a0": false, "a": true, " a ": true, longest: true, longest + "a": false,
	} {
		if got := canSend(body); got != want {
			t.Errorf("canSend of %d bytes, %.10q: %v", len(body), body, got)
		}
	}
}

// Covers the conditions of "First run" and "Donation reminder on an idle home
// screen".
func TestDueSheet(t *testing.T) {
	idle := Session{Screen: "home", Ready: true}
	both := Settings{DonationDue: true}
	donation := Settings{DonationDue: true, SetupDone: true}
	tests := []struct {
		name     string
		session  Session
		counts   Counts
		settings Settings
		open     Sheet
		busy     bool
		want     string
	}{
		{"both", idle, Counts{}, both, Sheet{}, false, "setup"},
		{"reminder", idle, Counts{}, donation, Sheet{}, false, "donation"},
		{"nothing due", idle, Counts{}, Settings{SetupDone: true}, Sheet{}, false, ""},
		{"start or session starting", Session{Screen: "home"}, Counts{}, both, Sheet{}, false, ""},
		{"session", Session{Screen: "transfer", Ready: true}, Counts{}, both, Sheet{}, false, ""},
		{"items to send", idle, Counts{ToSend: 1}, both, Sheet{}, false, ""},
		{"open sheet", idle, Counts{}, both, Sheet{Name: "about"}, false, ""},
		{"failure", Session{Screen: "home", Ready: true, Outcome: "unreachable"}, Counts{}, both, Sheet{}, false, ""},
		{"code entered", idle, Counts{}, both, Sheet{}, true, ""},
	}
	for _, tt := range tests {
		if got := dueSheet(tt.session, tt.counts, tt.settings, tt.open, tt.busy); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}
