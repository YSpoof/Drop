package tui

import (
	"slices"
	"strconv"
	"testing"
	"time"
)

// busyScreen is a transfer screen of 80x24 with 10,000 offers in one folder
// level and one running download.
func busyScreen() *transferScreen {
	sessions := &FakeSessions{}
	t := newTransferScreen(&services{}, sessions.New("", func(Event) {}), true)
	batch := make(events, 0, 10_005)
	batch = append(batch, CodeEvent{Code: "4821"}, connected)
	for i := range 10_000 {
		id := strconv.Itoa(i)
		batch = append(batch, offer(id, "arquivo "+id+".jpg"))
	}
	t.update(append(batch, state("0", ReceivedPulled), state("0", ReceivedReceiving)))
	t.view(80, 24)
	return t
}

// step reports progress of the running download, presses a key and renders.
func (t *transferScreen) step(key string, i int) {
	t.update(events{ProgressEvent{ID: "0", Bytes: int64(i % 100), Size: 100}})
	t.update(keyPress(key))
	t.view(80, 24)
}

func BenchmarkKeyAndView(b *testing.B) {
	t := busyScreen()
	keys := []string{"down", "down", "up"}
	i := 0
	for b.Loop() {
		t.step(keys[i%len(keys)], i)
		i++
	}
}

// Requirement: Stays responsive. The bound is the one of the specification,
// which is generous: a step takes far less than a millisecond, and the keys
// that go through all offers a few.
func TestLargeFolder(t *testing.T) {
	keys := []string{"down", "space", "a", "f", "9", "9", "backspace", "down", "enter", "tab", "down", "e", "x"}
	// The fastest of three runs, since other programs use the computer too.
	fastest := slices.Repeat([]time.Duration{time.Hour}, len(keys))
	for range 3 {
		screen := busyScreen()
		for i, key := range keys {
			start := time.Now()
			screen.step(key, i)
			fastest[i] = min(fastest[i], time.Since(start))
		}
	}
	for i, took := range fastest {
		if took > 100*time.Millisecond {
			t.Errorf("%q takes %v", keys[i], took)
		}
	}
}
