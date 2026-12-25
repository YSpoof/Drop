package transfer

import (
	"crypto/sha256"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// maxInteger is the largest number of 53 bits, which JavaScript holds exactly.
const maxInteger = 1<<53 - 1

// deviceIDPattern is the form of a device identifier in signaling.
var deviceIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// CleanText removes the control characters that a text item must not hold:
// all but tab, line feed and carriage return.
func CleanText(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r' {
			return -1
		}
		return r
	}, text)
}

func isHex(s string, length int) bool {
	return len(s) == length && strings.Trim(s, "0123456789abcdef") == ""
}

func isID(s string) bool { return isHex(s, IDLength) }

// isCount reports whether n can be a size, an offset or a number of bytes.
func isCount(n int64) bool { return n >= 0 && n <= maxInteger }

func (h Hello) valid() bool {
	return h.V != ProtocolVersion || deviceIDPattern.MatchString(h.DeviceID) && isID(h.SessionID)
}

// valid accepts every name: the receiver answers a name it rejects with fail.
func (o FileOffer) valid() bool {
	return isID(o.ID) && isCount(o.Size) && o.MTime >= -maxInteger && o.MTime <= maxInteger &&
		isHex(o.Head, 2*sha256.Size)
}

func (o TextOffer) valid() bool {
	return isID(o.ID) && len(o.Text) >= 1 && len(o.Text) <= MaxTextSize
}

func (p Pull) valid() bool {
	return !slices.ContainsFunc(p.Items, func(item PullItem) bool {
		return !isID(item.ID) || !isCount(item.Offset) || item.Stream == 0
	})
}

func (c Credit) valid() bool   { return isCount(c.Bytes) }
func (w Withdraw) valid() bool { return isID(w.ID) }
func (a Ack) valid() bool      { return isID(a.ID) }
func (s Stop) valid() bool     { return isID(s.ID) }
func (d Decline) valid() bool  { return isID(d.ID) }
func (f Fail) valid() bool     { return isID(f.ID) }
func (OffersEnd) valid() bool  { return true }
func (Bye) valid() bool        { return true }
