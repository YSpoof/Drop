package transfer

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
)

// Protocol constants of the link between two peers.
const (
	// ProtocolVersion is the peer protocol version sent in hello.
	ProtocolVersion = 2
	// Window is the most content bytes a sender may have sent beyond the
	// last credit, over all streams of a link.
	Window = 8 << 20
	// CreditStep is how many bytes a receiver may dispose of before it has
	// to send the next credit.
	CreditStep = 1 << 20
	// MaxControlSize is the largest control message, in bytes.
	MaxControlSize = 64 << 10
	// MaxTextSize is the longest text of a text item, in bytes.
	MaxTextSize = 16 << 10
	// HeadSize is how many first bytes of a file the head hash of its offer
	// covers.
	HeadSize = 64 << 10
	// IDLength is the number of lowercase hexadecimal digits of an item
	// identifier and of a session identifier.
	IDLength = 32
)

// Item kinds of an offer.
const (
	KindFile = "file"
	KindText = "text"
)

// Reasons of Fail. A peer may send other strings, which count as an unknown
// error.
const (
	ReasonRead     = "read"
	ReasonChanged  = "changed"
	ReasonWrite    = "write"
	ReasonSpace    = "space"
	ReasonSize     = "size"
	ReasonName     = "name"
	ReasonInUse    = "inUse"
	ReasonProtocol = "protocol"
)

// Errors of Decode. Receivers ignore a message that fails with either.
var (
	// ErrInvalidMessage means the data is too long, is not a JSON object, or
	// has a missing or invalid field.
	ErrInvalidMessage = errors.New("transfer: invalid message")
	// ErrUnknownType means the type field names no known message.
	ErrUnknownType = errors.New("transfer: unknown message type")
)

// Message is one control message between peers. The implementations are the
// message types of this package; receivers tell them apart with a type switch.
type Message interface {
	messageType() string
	valid() bool
}

// Hello is the first message of a peer. When V is not ProtocolVersion, Decode
// does not check the other fields, which another version may define otherwise.
type Hello struct {
	V         int    `json:"v"`
	DeviceID  string `json:"deviceId"`
	SessionID string `json:"sessionId"`
}

// FileOffer is an offer of kind "file". Name is the path as the peer sent it:
// the receiver has to check and clean it with CleanName.
type FileOffer struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	// MTime is in milliseconds since 1970-01-01 UTC.
	MTime int64 `json:"mtime"`
	// Head is the SHA-256 of the first HeadSize bytes, in hexadecimal.
	Head string `json:"head"`
}

// TextOffer is an offer of kind "text". Decode returns its text without the
// characters that CleanText removes.
type TextOffer struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// OffersEnd follows the offers of the items a peer had when the link opened.
type OffersEnd struct{}

// Withdraw removes an offer of the sender.
type Withdraw struct {
	ID string `json:"id"`
}

// Pull asks the sender for the content of items, in this order.
type Pull struct {
	Items []PullItem `json:"items"`
}

// PullItem is one item of a Pull. Offset is the number of bytes the receiver
// holds already, and Stream the number it chose for this transfer. Decode
// cannot check that Offset is at most the size of the item.
type PullItem struct {
	ID     string `json:"id"`
	Offset int64  `json:"offset"`
	Stream uint32 `json:"stream"`
}

// UnmarshalJSON parses an item and fails when one of its fields is absent.
func (p *PullItem) UnmarshalJSON(data []byte) error {
	type plain PullItem
	_, err := unmarshalRequired(data, (*plain)(p), "id", "offset", "stream")
	return err
}

// Credit tells how many content bytes the receiver has stored or dropped since
// the link opened.
type Credit struct {
	Bytes int64 `json:"bytes"`
}

// Ack tells the sender that the receiver has the item.
type Ack struct {
	ID string `json:"id"`
}

// Stop ends the transfer of an item. The offer stays.
type Stop struct {
	ID string `json:"id"`
}

// Decline tells the sender that the receiver does not want the item.
type Decline struct {
	ID string `json:"id"`
}

// Fail reports an error of one item. Stream is that of the pull it belongs to,
// and 0 when the item has no open stream.
type Fail struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
	Stream uint32 `json:"stream,omitzero"`
}

// Bye tells the peer that the user ended the session.
type Bye struct{}

func (Hello) messageType() string     { return "hello" }
func (FileOffer) messageType() string { return "offer" }
func (TextOffer) messageType() string { return "offer" }
func (OffersEnd) messageType() string { return "offersEnd" }
func (Withdraw) messageType() string  { return "withdraw" }
func (Pull) messageType() string      { return "pull" }
func (Credit) messageType() string    { return "credit" }
func (Ack) messageType() string       { return "ack" }
func (Stop) messageType() string      { return "stop" }
func (Decline) messageType() string   { return "decline" }
func (Fail) messageType() string      { return "fail" }
func (Bye) messageType() string       { return "bye" }

// Encode returns the wire form of a message, with the type field first. It
// fails when that form is longer than MaxControlSize.
func Encode(m Message) ([]byte, error) {
	body, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("transfer: encode %s: %w", m.messageType(), err)
	}
	out := []byte(`{"type":"` + m.messageType() + `"`)
	switch m.(type) {
	case FileOffer:
		out = append(out, `,"kind":"`+KindFile+`"`...)
	case TextOffer:
		out = append(out, `,"kind":"`+KindText+`"`...)
	}
	if len(body) > len("{}") {
		out = append(out, ',')
	}
	out = append(out, body[1:]...)
	if len(out) > MaxControlSize {
		return nil, fmt.Errorf("transfer: encode %s: %d bytes is too long", m.messageType(), len(out))
	}
	return out, nil
}

// maxPullItems is how many items of the longest possible form fit into one
// pull message.
const maxPullItems = (MaxControlSize - len(`{"type":"pull","items":[]}`)) /
	len(`,{"id":"00000000000000000000000000000000","offset":9007199254740991,"stream":4294967295}`)

// SplitPull puts items, in their order, into as many pull messages as needed
// for each to stay within MaxControlSize. The messages share the array of
// items.
func SplitPull(items []PullItem) []Pull {
	var pulls []Pull
	for chunk := range slices.Chunk(items, maxPullItems) {
		pulls = append(pulls, Pull{Items: chunk})
	}
	return pulls
}

// Decode parses one control message. It ignores unknown fields and fails with
// ErrInvalidMessage or ErrUnknownType.
func Decode(data []byte) (Message, error) {
	if len(data) > MaxControlSize {
		return nil, fmt.Errorf("%w: %d bytes is too long", ErrInvalidMessage, len(data))
	}
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidMessage, err)
	}
	switch head.Type {
	case "hello":
		return decodeAs[Hello](data, "v")
	case "offer":
		return decodeOffer(data)
	case "offersEnd":
		return decodeAs[OffersEnd](data)
	case "withdraw":
		return decodeAs[Withdraw](data, "id")
	case "pull":
		return decodeAs[Pull](data, "items")
	case "credit":
		return decodeAs[Credit](data, "bytes")
	case "ack":
		return decodeAs[Ack](data, "id")
	case "stop":
		return decodeAs[Stop](data, "id")
	case "decline":
		return decodeAs[Decline](data, "id")
	case "fail":
		return decodeAs[Fail](data, "id", "reason")
	case "bye":
		return decodeAs[Bye](data)
	default:
		return nil, ErrUnknownType
	}
}

func decodeOffer(data []byte) (Message, error) {
	var offer struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(data, &offer); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidMessage, err)
	}
	switch offer.Kind {
	case KindFile:
		return decodeAs[FileOffer](data, "id", "name", "size", "mtime", "head")
	case KindText:
		m, err := decodeAs[TextOffer](data, "id", "text")
		if err != nil {
			return nil, err
		}
		text := m.(TextOffer)
		text.Text = CleanText(text.Text)
		return text, nil
	default:
		return nil, fmt.Errorf("%w: unknown item kind", ErrInvalidMessage)
	}
}

// decodeAs parses a message of type T that must have the required fields.
func decodeAs[T Message](data []byte, required ...string) (Message, error) {
	var m T
	fields, err := unmarshalRequired(data, &m, required...)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidMessage, err)
	}
	// The stream of a fail is the only optional field. When it is there, it
	// has to be a stream number.
	fail, isFail := Message(m).(Fail)
	if !m.valid() || isFail && fail.Stream == 0 && fields["stream"] != nil {
		return nil, fmt.Errorf("%w: invalid field in %s", ErrInvalidMessage, m.messageType())
	}
	return m, nil
}

// unmarshalRequired parses a JSON object into v and returns its fields. Each
// required field must be there and not be null.
func unmarshalRequired(data []byte, v any, required ...string) (map[string]jsontext.Value, error) {
	if err := json.Unmarshal(data, v); err != nil {
		return nil, err
	}
	var fields map[string]jsontext.Value
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	for _, name := range required {
		if kind := fields[name].Kind(); kind == 0 || kind == 'n' {
			return nil, fmt.Errorf("field %q is missing", name)
		}
	}
	return fields, nil
}
