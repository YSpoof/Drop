package transfer

import (
	"bytes"
	"encoding/hex"
	"testing"
)

// frame builds a frame the way a sender does, around content that is already in
// its place behind the header.
func frame(stream uint32, content []byte) []byte {
	buf := make([]byte, FrameHeaderSize+len(content))
	copy(buf[FrameHeaderSize:], content)
	PutFrameHeader(buf, stream)
	return buf
}

func TestScenarioFrameLayout(t *testing.T) {
	if got, want := frame(7, []byte("abc")), []byte{0, 0, 0, 7, 0x61, 0x62, 0x63}; !bytes.Equal(got, want) {
		t.Errorf("frame = % x, want % x", got, want)
	}
	if got, want := EndFrame(7), []byte{0, 0, 0, 7}; !bytes.Equal(got, want) {
		t.Errorf("EndFrame = % x, want % x", got, want)
	}
}

func TestParseFrame(t *testing.T) {
	// Scenario "Empty file": its only frame is the end of the stream.
	stream, content, ok := ParseFrame(EndFrame(9))
	if stream != 9 || len(content) != 0 || !ok {
		t.Errorf("ParseFrame of an end frame = %d, % x, %v", stream, content, ok)
	}
	for length := range FrameHeaderSize {
		if _, _, ok := ParseFrame(make([]byte, length)); ok {
			t.Errorf("a message of %d bytes is accepted", length)
		}
	}
	buf := frame(1, []byte("x"))
	if _, content, _ := ParseFrame(buf); &content[0] != &buf[FrameHeaderSize] {
		t.Error("ParseFrame copied the content")
	}
}

func TestFrameExamples(t *testing.T) {
	examples := readVectors(t).Frames
	if len(examples) == 0 {
		t.Fatal("testdata has no frames")
	}
	for _, example := range examples {
		t.Run(example.Name, func(t *testing.T) {
			wire, err := hex.DecodeString(example.Hex)
			if err != nil {
				t.Fatal(err)
			}
			stream, content, ok := ParseFrame(wire)
			if !ok || stream != example.Stream {
				t.Fatalf("ParseFrame = %d, %v, want stream %d", stream, ok, example.Stream)
			}
			got := frame(stream, content)
			if len(content) == 0 {
				got = EndFrame(stream)
			}
			if !bytes.Equal(got, wire) {
				t.Errorf("frame = %x, want %s", got, example.Hex)
			}
		})
	}
}

func TestFrameSize(t *testing.T) {
	tests := []struct {
		name    string
		peerMax uint32
		want    int
	}{
		{"scenario Unknown maximum", 0, 65536},
		{"pion without a stated maximum", 65535, 65535},
		{"below the cap", 16384, 16384},
		{"the cap", 262144, 262144},
		{"above the cap", 262145, 262144},
		{"scenario Very large maximum", 1073741823, 262144},
		{"largest value", ^uint32(0), 262144},
		{"too small for any content", 1, 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := FrameSize(tt.peerMax); got != tt.want {
				t.Errorf("FrameSize(%d) = %d, want %d", tt.peerMax, got, tt.want)
			}
		})
	}
}
