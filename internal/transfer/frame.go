package transfer

import "encoding/binary"

// A data frame is the stream number as a 4-byte big-endian integer, followed
// by content bytes. A frame without content marks the end of the stream.
const (
	// FrameHeaderSize is the length of the stream number of a frame.
	FrameHeaderSize = 4
	// DefaultFrameSize is the largest frame, header included, for a peer
	// that states no maximum message size.
	DefaultFrameSize = 64 << 10
	// MaxFrameSize is the largest frame, header included, for any peer.
	MaxFrameSize = 256 << 10
)

// FrameSize returns the largest frame, header included, for a peer with the
// given maximum message size. It is 0 when the peer states none. A peer that
// states that it has no limit is passed as any number of at least
// MaxFrameSize. The result always has room for one content byte.
func FrameSize(peerMax uint32) int {
	if peerMax == 0 {
		return DefaultFrameSize
	}
	return max(FrameHeaderSize+1, int(min(peerMax, MaxFrameSize)))
}

// PutFrameHeader writes the stream number into the first FrameHeaderSize bytes
// of frame. A sender reads content straight into frame[FrameHeaderSize:] and
// then sends the header and the bytes it read.
func PutFrameHeader(frame []byte, stream uint32) {
	binary.BigEndian.PutUint32(frame, stream)
}

// EndFrame returns the frame that marks the end of a stream.
func EndFrame(stream uint32) []byte {
	return binary.BigEndian.AppendUint32(nil, stream)
}

// ParseFrame splits a frame into its stream number and its content, which
// shares the array of frame and is empty at the end of the stream. It reports
// false for a message that is too short to be a frame.
func ParseFrame(frame []byte) (stream uint32, content []byte, ok bool) {
	if len(frame) < FrameHeaderSize {
		return 0, nil, false
	}
	return binary.BigEndian.Uint32(frame), frame[FrameHeaderSize:], true
}
