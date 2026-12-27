package web

import (
	"strconv"
	"strings"

	"drop/internal/text"
)

// The structs of the bridge between the scripts and the templates. Only
// ui/shell.js sends and hears them. The names of the fields are the keys of the
// event details, so shell.js and these structs change together.
type (
	// Session is what the page shows of a session. Screen is home, joining,
	// waiting or transfer. Link is none, connecting, connected, reconnecting or
	// ended. Problem and Outcome are codes of the feed.
	Session struct {
		Ready      bool // the user can host or join
		Screen     string
		Link       string
		Role       string
		Code       string
		ShareLink  string
		Peer       string
		Lan        bool
		HostAway   bool
		ServerLost bool
		Problem    string
		RetryAfter int // seconds until a code is accepted again
		Outcome    string
	}

	// Counts are the numbers of items that the page needs outside the trays.
	Counts struct {
		ToSend      int
		ToSendTexts int // how many of ToSend are texts
		Unfinished  int
	}

	// Settings are the stored values, also the way back when the user saves them.
	Settings struct {
		Name          string
		AutoDownload  bool
		Notify        bool
		NotifyBlocked bool
		SetupDone     bool
		DonationDue   bool
		Developer     bool
	}

	// Stats are the statistics, with the sizes as text.
	Stats struct {
		SentFiles     int
		SentSize      string
		ReceivedFiles int
		ReceivedSize  string
	}

	// Browser is what the page knows about the browser. InstallWay is prompt, ios,
	// menu or "", as ui/install.js states. Phone is also true for a tablet.
	// CanNotify says whether the browser has notifications at all.
	Browser struct {
		Missing     []string
		DefaultName string
		InstallWay  string
		Installed   bool
		Phone       bool
		CanNotify   bool
	}

	// Toast is a visible message. Label names its action and can be empty.
	Toast struct {
		Id    int
		Kind  string
		Text  string
		Label string
	}

	// ToastHold says that By, which is pointer or focus, is on a message or has
	// left it.
	ToastHold struct {
		Id   int
		By   string
		Held bool
	}

	// Sheet is the open sheet, without a name when none is open. The one named text
	// asks the user to paste there when PasteThere is set.
	Sheet struct {
		Name       string
		PasteThere bool
	}

	// SheetRequest opens a sheet. While another one is open, it changes nothing. A
	// Text replaces what the sheet named text kept from before, and goes to its end
	// while that sheet is open.
	SheetRequest struct {
		Name       string
		Text       string
		PasteThere bool
	}
)

// mismatch stands in the fallback of every detail that the scripts send. A detail
// that does not fit its struct gives the fallback, without a report of its own.
const mismatch = "drop:mismatch"

// The functions below also run in the browser.

const codeLength = 4

func digitsOf(value string) string {
	digits := ""
	for _, r := range value {
		if r >= '0' && r <= '9' {
			digits += string(r)
		}
	}
	return digits
}

// linkCode returns the code of a share link in a text, or "".
func linkCode(value string) string {
	for _, mark := range []string{"?c=", "&c="} {
		parts := strings.Split(value, mark)
		if len(parts) < 2 {
			continue
		}
		code := ""
		for _, r := range parts[1] {
			if r < '0' || r > '9' {
				break
			}
			code += string(r)
		}
		if len(code) == codeLength {
			return code
		}
	}
	return ""
}

// enteredCode returns the digits of the code field after an input. before is what
// it held, and value what the browser put into it, by typing or pasting. A digit
// after a complete code starts the next one, and a text that is neither a code
// nor a share link changes nothing.
func enteredCode(before, value string) string {
	if code := linkCode(value); code != "" {
		return code
	}
	digits := digitsOf(value)
	if len(before) == codeLength && digits != before {
		digits = strings.TrimPrefix(digits, before)
	}
	if len(digits) > codeLength || strings.Contains(value, "://") {
		return before
	}
	return digits
}

// bringsCode says whether an input holds a whole code or share link of its own,
// also when it is the code that the field had before.
func bringsCode(before, value string) bool {
	return linkCode(value) != "" || digitsOf(value) == before+before ||
		strings.ReplaceAll(value, " ", "") == before
}

// withoutLast returns a code without its last digit.
func withoutLast(code string) string {
	shorter, last := "", ""
	for _, r := range code {
		shorter += last
		last = string(r)
	}
	return shorter
}

// digitAt returns the digit at a place of a code, from 0, or "".
func digitAt(code string, place int) string {
	for i, r := range code {
		if i == place {
			return string(r)
		}
	}
	return ""
}

// outcomeOf returns why the session ended or could not start, as a code of
// ConnectFailures and SessionEndings.
func outcomeOf(s Session) string {
	if s.Outcome == "joinFailed" {
		return s.Problem
	}
	return s.Outcome
}

// failureOf returns the code for ConnectFailures of what the home screen says.
func failureOf(s Session) string {
	switch {
	case s.Screen != "home":
		return ""
	case s.RetryAfter > 0:
		return "rateLimited"
	case s.Problem == "rateLimited":
		return "" // The time has passed.
	default:
		return outcomeOf(s)
	}
}

func failureText(words []text.Words, s Session) string {
	return text.FillWords(text.WordsFor(words, failureOf(s)), "{code}", s.Code)
}

// codeRefused says whether the failure is about the code in the field.
func codeRefused(s Session) bool { return s.Role != "host" && failureOf(s) != "" }

// countText returns the words for a number, from a list with none, one and many.
func countText(words []text.Words, n int) string {
	switch n {
	case 0:
		return text.WordsFor(words, "none")
	case 1:
		return text.WordsFor(words, "one")
	default:
		return text.FillWords(text.WordsFor(words, "many"), "{n}", strconv.Itoa(n))
	}
}

// keptCode returns what the code field shows when the home screen appears: the
// code that this device tried to join, so that the user can correct it. A code
// that is gone is not worth a correction.
func keptCode(s Session) string {
	if s.Role == "guest" && s.RetryAfter == 0 && s.Outcome != "" && !codeGone(s) {
		return s.Code
	}
	return ""
}

// toSendText says what waits for a device, as files unless a text is among it.
func toSendText(files, items []text.Words, c Counts) string {
	if c.ToSendTexts > 0 {
		return countText(items, c.ToSend)
	}
	return countText(files, c.ToSend)
}

// dueSheet returns the sheet that an idle home screen opens by itself, or "": the
// first run, and after it the donation reminder. busy says that the user is
// about to enter a code there, or reads why a connection failed.
func dueSheet(s Session, c Counts, set Settings, open Sheet, busy bool) string {
	idle := s.Screen == "home" && s.Ready && failureOf(s) == "" && !busy
	if !idle || open.Name != "" || c.ToSend > 0 {
		return ""
	}
	if !set.SetupDone {
		return "setup"
	}
	if set.DonationDue {
		return "donation"
	}
	return ""
}

// downloadModeOf returns the choice of the first run that a stored value means.
func downloadModeOf(set Settings) string {
	if set.AutoDownload {
		return "all"
	}
	return "choose"
}

func inSession(s Session) bool { return s.Screen == "waiting" || s.Screen == "transfer" }

func reconnecting(s Session) bool { return s.Link == "reconnecting" }

// reconnectingText says that the link is lost and what happens to the transfers.
// Only the native engine of the desktop app continues a download.
func reconnectingText(s Session, d Desktop) string {
	switch {
	case !reconnecting(s):
		return ""
	case onDesktop(d):
		return text.ConnectionLost + " " + text.Continues
	default:
		return text.ConnectionLost + " " + text.DownloadsStopped
	}
}

// isOver says whether the session has ended and its lists are still in view.
func isOver(s Session) bool { return s.Link == "ended" }

// missingText returns what helps, for all that the browser lacks.
func missingText(words []text.Words, missing []string) string {
	all := ""
	for _, code := range missing {
		if all != "" {
			all += " "
		}
		all += text.WordsFor(words, code)
	}
	return all
}

// maxText is the most bytes of a text that the feed takes.
const maxText = 16 << 10

// cleanText returns what the engine sends of a text: it leaves out the control
// characters except tabs and line ends.
func cleanText(body string) string {
	clean := ""
	for _, r := range body {
		if r == '\t' || r == '\n' || r == '\r' || r >= ' ' && r < 0x7f || r > 0x9f {
			clean += string(r)
		}
	}
	return clean
}

func isTooLong(body string) bool { return len(body) > maxText }

func canSend(body string) bool { return strings.TrimSpace(body) != "" && !isTooLong(body) }

// losesTransfers says whether leaving now would stop transfers.
func losesTransfers(s Session, c Counts) bool {
	return c.Unfinished > 0 && inSession(s) && !isOver(s)
}

func endingText(words []text.Words, s Session) string {
	if !isOver(s) {
		return ""
	}
	return text.FillWords(text.WordsFor(words, outcomeOf(s)), "{code}", s.Code)
}

// codeGone says whether the session was lost because its code no longer leads to
// the host. A new session with that code could reach a stranger.
func codeGone(s Session) bool { return s.Outcome == "lost" && s.Problem == "invalid" }

// canRetry says whether the same code can lead back to the session.
func canRetry(s Session) bool {
	return isOver(s) && s.Outcome == "lost" && s.Role == "guest" && !codeGone(s)
}

// needsUpdate says whether the two sides have versions that do not fit.
func needsUpdate(s Session) bool {
	return s.Outcome == "updateNeeded" || s.Outcome == "serverUnsupported"
}

func peerName(s Session) string {
	if s.Peer == "" {
		return text.OtherDevice
	}
	return s.Peer
}

// linkIsSaid says whether another live region, or the heading that takes the
// focus, tells the state of the link, so that no change is read out twice.
func linkIsSaid(s Session) bool {
	return s.Screen == "joining" || isOver(s) || s.Problem != ""
}

// linkState returns the state of the link in words, for the strip.
func linkState(s Session) string {
	if s.Screen == "waiting" && s.Link == "none" {
		return text.LinkState("waiting")
	}
	return text.LinkState(s.Link)
}

func qrAddress(code string) string { return "/qr?c=" + code }
