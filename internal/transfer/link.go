package transfer

import "context"

// Link is one connection to the peer: a channel for control messages and a
// channel for data frames, both ordered and reliable, with no order between
// them. The WebRTC link of internal/rtc implements it; tests use an in-memory
// pair.
type Link interface {
	// SendControl queues one encoded control message. It never waits. It
	// fails only when the link has ended.
	SendControl(message []byte) error

	// ControlBuffered returns the bytes of control messages that are queued
	// and not yet sent. The engine pauses new offers while it is high.
	ControlBuffered() int

	// SendFrame sends one data frame, header included. It waits while the
	// link has too much data buffered, and returns early when ctx ends or the
	// link ends. The link keeps no reference to frame after it returns.
	SendFrame(ctx context.Context, frame []byte) error

	// FrameSize returns the largest data frame, header included, that the
	// peer accepts on this link.
	FrameSize() int

	// Control yields the incoming control messages in order. It is closed
	// when the link ends.
	Control() <-chan []byte

	// Frames yields the incoming data frames in order. It is closed when the
	// link ends. The receiver owns each frame it takes.
	Frames() <-chan []byte

	// Done is closed when the link has ended for any reason.
	Done() <-chan struct{}

	// Close ends the link. It is safe to call more than once.
	Close() error
}
