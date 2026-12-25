// Package rtc connects two paired Drop clients directly over WebRTC.
package rtc

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/pion/webrtc/v4"
)

// linkIDBytes is the number of random bytes in a link identifier.
const linkIDBytes = 8

// Values of the type field of a negotiation message.
const (
	typeDescription = "description"
	typeCandidate   = "candidate"
)

// Errors of Decode. Receivers ignore a message that fails with either.
var (
	// ErrInvalidNegotiation means the data is not a JSON object with the
	// expected fields.
	ErrInvalidNegotiation = errors.New("rtc: invalid negotiation message")
	// ErrUnknownNegotiation means the type field names no known message.
	ErrUnknownNegotiation = errors.New("rtc: unknown negotiation message type")
)

// Negotiation is the content of one signaling.Signal: a Description or a
// Candidate. Receivers tell them apart with a type switch.
type Negotiation interface {
	// LinkID returns the identifier of the connection the message belongs to.
	LinkID() string
}

// Description carries the offer or the answer of a link.
type Description struct {
	Link        string                    `json:"link"`
	Description webrtc.SessionDescription `json:"description"`
}

// Candidate carries one ICE candidate of a link.
type Candidate struct {
	Link      string                  `json:"link"`
	Candidate webrtc.ICECandidateInit `json:"candidate"`
}

// LinkID returns the identifier of the described link.
func (d Description) LinkID() string { return d.Link }

// LinkID returns the identifier of the link the candidate belongs to.
func (c Candidate) LinkID() string { return c.Link }

// NewLinkID returns a random identifier for a new link. The guest chooses one
// for each new connection.
func NewLinkID() string {
	id := make([]byte, linkIDBytes)
	rand.Read(id) // It never fails.
	return hex.EncodeToString(id)
}

// Encode returns the wire form of a negotiation message, with the type field
// first.
func Encode(n Negotiation) (jsontext.Value, error) {
	var message any
	switch n := n.(type) {
	case Description:
		message = struct {
			Type string `json:"type"`
			Description
		}{typeDescription, n}
	case Candidate:
		message = struct {
			Type string `json:"type"`
			Candidate
		}{typeCandidate, n}
	default:
		return nil, ErrUnknownNegotiation
	}
	data, err := json.Marshal(message)
	if err != nil {
		return nil, fmt.Errorf("rtc: encode negotiation message: %w", err)
	}
	return data, nil
}

// Decode parses and validates one negotiation message. It ignores unknown
// fields. It fails with ErrInvalidNegotiation or ErrUnknownNegotiation.
func Decode(data jsontext.Value) (Negotiation, error) {
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidNegotiation, err)
	}
	switch head.Type {
	case typeDescription:
		return decodeDescription(data)
	case typeCandidate:
		return decodeCandidate(data)
	default:
		return nil, ErrUnknownNegotiation
	}
}

func decodeDescription(data jsontext.Value) (Negotiation, error) {
	var d Description
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidNegotiation, err)
	}
	kind := d.Description.Type
	if kind != webrtc.SDPTypeOffer && kind != webrtc.SDPTypeAnswer {
		return nil, fmt.Errorf("%w: description is neither offer nor answer", ErrInvalidNegotiation)
	}
	if d.Description.SDP == "" {
		return nil, fmt.Errorf("%w: empty sdp", ErrInvalidNegotiation)
	}
	if err := checkLinkID(d.Link); err != nil {
		return nil, err
	}
	return d, nil
}

func decodeCandidate(data jsontext.Value) (Negotiation, error) {
	var c Candidate
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidNegotiation, err)
	}
	// Browsers mark the end of candidates with an empty one. The protocol does
	// not signal it.
	if c.Candidate.Candidate == "" {
		return nil, fmt.Errorf("%w: empty candidate", ErrInvalidNegotiation)
	}
	if err := checkLinkID(c.Link); err != nil {
		return nil, err
	}
	return c, nil
}

func checkLinkID(id string) error {
	if len(id) != hex.EncodedLen(linkIDBytes) {
		return fmt.Errorf("%w: link has %d characters", ErrInvalidNegotiation, len(id))
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return fmt.Errorf("%w: link is not lowercase hexadecimal", ErrInvalidNegotiation)
		}
	}
	return nil
}
