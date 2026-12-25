package transfer

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"hash"
	"io"
	"math/rand/v2"
	"path/filepath"
	"runtime"
	"testing"
	"testing/synctest"
	"time"
)

// startPair links two engines.
func startPair(t *testing.T, a, b *engineTest) {
	t.Helper()
	left, right := newMemLinks(0)
	t.Cleanup(func() { left.Close() })
	for _, end := range []struct {
		engine *Engine
		link   *memLink
	}{{a.engine, left}, {b.engine, right}} {
		go end.engine.Serve(t.Context(), end.link, nil)
	}
	synctest.Wait()
}

// Requirement "Stop by the receiver", scenario "Stop during the transfer".
func TestScenarioStopDuringTheTransfer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sender, receiver := newEngineTest(t), newEngineTest(t)
		data := testBytes(1000)
		big, small := sender.addSource(newTestSource("big", testBytes(3*Window))), sender.addSource(newTestSource("small", data))
		startPair(t, sender, receiver)
		receiver.sink.writes.close()
		receiver.engine.Pull(big.ID, small.ID)
		receiver.expectEvents(
			OfferReceived{ID: big.ID, Kind: KindFile, Name: "big", Size: 3 * Window},
			OfferReceived{ID: small.ID, Kind: KindFile, Name: "small", Size: 1000},
			ReceivedState{ID: big.ID, State: StatePulled}, ReceivedState{ID: small.ID, State: StatePulled},
			ReceivedState{ID: big.ID, State: StateReceiving})
		sender.takeEvents()

		receiver.engine.Stop(big.ID)
		sender.expectEvents(ownState(big, StateOffered), ownState(small, StateSending)) // the window is still full
		receiver.sink.writes.open()
		// The ack may come before the send worker has reported the end.
		if states := pick[OwnState](sender.takeEvents()); len(states) == 0 || states[len(states)-1] != ownState(small, StateDelivered) {
			t.Errorf("events %+v", states)
		}
		receiver.expectFile("small", data)

		// The offer is still there.
		receiver.engine.Pull(big.ID)
		synctest.Wait()
		receiver.expectFile("big", testBytes(3*Window))
	})
}

// Requirement "Withdrawing an offer", scenario "Withdrawn during the
// transfer".
func TestScenarioWithdrawnDuringTheTransfer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sender, receiver := newEngineTest(t), newEngineTest(t)
		data := testBytes(1000)
		big, small := sender.addSource(newTestSource("big", testBytes(3*Window))), sender.addSource(newTestSource("small", data))
		startPair(t, sender, receiver)
		receiver.sink.writes.close()
		receiver.engine.Pull(big.ID, small.ID)
		receiver.takeEvents()

		sender.engine.Remove(big.ID)
		receiver.expectEvents(OfferRemoved{ID: big.ID})
		receiver.sink.writes.open()
		synctest.Wait()
		receiver.expectFile("small", data)
		if receiver.sink.fileCount() != 1 || receiver.sink.openItems() != 0 {
			t.Error("the withdrawn item was kept")
		}
	})
}

// Two engines with real files, the way a client uses them.
func TestPairWithFiles(t *testing.T) {
	path, dir := writeSource(t, testBytes(300_000)), t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		sink := openSink(t, dir)
		sender := newEngineTest(t)
		receiver := newEngineTest(t, func(cfg *Config) { cfg.Sink, cfg.AutoDownload = sink, true })
		sender.engine.AddFile(path)
		startPair(t, sender, receiver)
		synctest.Wait()
		expectContent(t, sink, filepath.Base(path), testBytes(300_000))
		if states := pick[OwnState](sender.takeEvents()); len(states) == 0 || states[len(states)-1].State != StateDelivered {
			t.Errorf("events %+v", states)
		}
	})
}

// realPair links two engines that pull everything, on the real clock. Each
// received item that is done sends a value on the channel of its engine.
type realPair struct {
	engines [2]*Engine
	done    [2]chan ReceivedState
	close   func()
}

func newRealPair(t *testing.T, delay time.Duration, sinks [2]Sink, change ...func(*Config)) *realPair {
	goroutines := runtime.NumGoroutine()
	p := &realPair{}
	served := make(chan error, 2)
	links := [2]*memLink{}
	links[0], links[1] = newMemLinks(delay)
	for i := range 2 {
		done := make(chan ReceivedState, 2000)
		p.done[i] = done
		cfg := Config{DeviceID: fmt.Sprint(i), Sink: sinks[i], AutoDownload: true, OnEvent: func(event Event) {
			if state, ok := event.(ReceivedState); ok && (state.State == StateDone || state.State == StateFailed) {
				done <- state
			}
		}}
		for _, f := range change {
			f(&cfg)
		}
		p.engines[i] = NewEngine(cfg)
	}
	for i := range 2 {
		go func() { served <- p.engines[i].Serve(t.Context(), links[i], nil) }()
	}
	p.close = func() {
		t.Helper()
		p.engines[0].Close()
		p.engines[1].Close()
		<-served
		<-served
		// The goroutines of the link end right after it.
		for deadline := time.Now().Add(10 * time.Second); runtime.NumGoroutine() > goroutines; runtime.Gosched() {
			if time.Now().After(deadline) {
				t.Fatalf("%d goroutines left, %d before", runtime.NumGoroutine(), goroutines)
			}
		}
	}
	return p
}

// wait returns when one engine has received count items.
func (p *realPair) wait(t *testing.T, engine, count int) {
	t.Helper()
	timeout := time.After(2 * time.Minute)
	for range count {
		select {
		case state := <-p.done[engine]:
			if state.State != StateDone {
				t.Fatalf("event %+v", state)
			}
		case <-timeout:
			t.Fatal("the transfer does not end")
		}
	}
}

// Requirement "Order of sending", scenario "Many small files", with two
// engines. The time is that on the clock of the bubble, the pure waiting for
// the link: one round trip for each file would take 50 seconds.
func TestManySmallFiles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const count, trip = 1000, 25 * time.Millisecond
		sender := newEngineTest(t)
		receiver := newEngineTest(t, func(cfg *Config) { cfg.AutoDownload = true })
		data := testBytes(1024)
		for i := range count {
			sender.engine.AddSource(newTestSource(fmt.Sprint(i), data))
		}
		sender.takeEvents()
		left, right := newMemLinks(trip)
		defer left.Close()
		go sender.engine.Serve(t.Context(), left, nil)
		go receiver.engine.Serve(t.Context(), right, nil)
		time.Sleep(5*trip + time.Millisecond) // hello, offers, pulls, content and acks
		delivered := 0
		for _, state := range pick[OwnState](sender.takeEvents()) {
			if state.State == StateDelivered {
				delivered++
			}
		}
		if delivered != count {
			t.Errorf("%d files delivered after %v, want %d", delivered, 5*trip, count)
		}
		for i := range count {
			receiver.expectFile(fmt.Sprint(i), data)
		}
	})
}

// Requirement "Order of sending", scenario "Both directions": one direction
// completes while the other one has content on its way.
func TestScenarioBothDirections(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := newEngineTest(t), newEngineTest(t)
		data := testBytes(3 * Window)
		fromA, fromB := a.addSource(newTestSource("from a", data)), b.addSource(newTestSource("from b", data))
		startPair(t, a, b)
		b.sink.writes.close()
		b.engine.Pull(fromA.ID)
		synctest.Wait()
		a.engine.Pull(fromB.ID)
		synctest.Wait()
		a.expectFile("from b", data)
		if events := pick[OwnState](a.takeEvents()); events[len(events)-1] != ownState(fromA, StateSending) {
			t.Errorf("events %+v, want the held direction to go on", events)
		}
		b.sink.writes.open()
		synctest.Wait()
		b.expectFile("from a", data)
	})
}

// randomSource yields random bytes from a seed. It keeps none of them, because
// the race detector multiplies the memory of a test.
type randomSource struct {
	content Content
	seed    [32]byte
}

func newRandomSource(name string, size int64) *randomSource {
	s := &randomSource{content: Content{Name: name, Size: size}}
	copy(s.seed[:], name)
	s.content.Head, _ = headOf(s.reader())
	return s
}

func (s *randomSource) reader() io.Reader {
	return io.LimitReader(rand.NewChaCha8(s.seed), s.content.Size)
}

func (s *randomSource) Content() Content                  { return s.content }
func (s *randomSource) Open(int64) (io.ReadCloser, error) { return io.NopCloser(s.reader()), nil }

// hashSink receives one item and keeps only its hash.
type hashSink struct {
	*memSink
	size int64
	sum  hash.Hash
}

func (s *hashSink) Open(string, Content) (int64, error) { return 0, nil }

func (s *hashSink) Write(_ string, data []byte) error {
	s.size += int64(len(data))
	_, err := s.sum.Write(data)
	return err
}

func (s *hashSink) Finish(string) (StoredFile, error) {
	return StoredFile{Name: "big", Size: s.size}, nil
}

// Two large files in both directions, on the real clock.
func TestLargeFiles(t *testing.T) {
	const size = 100 << 20
	sinks := [2]*hashSink{{memSink: newMemSink(), sum: sha256.New()}, {memSink: newMemSink(), sum: sha256.New()}}
	sources := [2]*randomSource{newRandomSource("left", size), newRandomSource("right", size)}
	p := newRealPair(t, 0, [2]Sink{sinks[0], sinks[1]})
	start := time.Now()
	for i := range 2 {
		p.engines[i].AddSource(sources[i])
	}
	p.wait(t, 0, 1)
	p.wait(t, 1, 1)
	took := time.Since(start)
	p.close()
	t.Logf("100 MiB in both directions: %v, %.0f MiB/s each", took, 100/took.Seconds())
	for i := range 2 {
		want := sha256.New()
		if _, err := io.Copy(want, sources[i].reader()); err != nil {
			t.Fatal(err)
		}
		if got := sinks[1-i]; got.size != size || !bytes.Equal(got.sum.Sum(nil), want.Sum(nil)) {
			t.Errorf("the file of engine %d differs", i)
		}
	}
}
