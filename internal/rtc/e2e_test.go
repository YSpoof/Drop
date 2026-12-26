package rtc_test

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"drop/internal/rtc"
	"drop/internal/transfer"
)

// stepLimit is how long one step may take on a busy computer, without the time
// for the content of large files.
const stepLimit = 3 * time.Minute

// TestEndToEnd runs the whole native stack: engines with real files, sessions, a
// signaling server and WebRTC links on this computer.
func TestEndToEnd(t *testing.T) {
	t.Run("1 MiB", func(t *testing.T) { testEndToEnd(t, 1<<20) })
	t.Run("200 MiB", func(t *testing.T) {
		if testing.Short() {
			t.Skip("moves 400 MiB")
		}
		testEndToEnd(t, 200<<20)
	})
}

// testEndToEnd sends a large file of the given size in each direction.
func testEndToEnd(t *testing.T, size int64) {
	checkNoGoroutinesLeft(t)
	if dir := os.Getenv("GOTMPDIR"); dir != "" {
		t.Setenv("TMPDIR", dir) // The files are too large for a /tmp in memory.
	}
	s := newScene(t)
	peers := []*peer{s.host, s.guest}
	// What each peer has to have in its download folder at the end.
	want := map[*peer]map[string]file{s.host: {}, s.guest: {}}
	seed := byte(0)
	add := func(from *peer, name string, size int64) {
		t.Helper()
		seed++
		want[from.other()][name] = writeFile(t, filepath.Join(from.sources, filepath.FromSlash(name)), size, seed)
	}

	steps := []struct {
		name string
		run  func(t *testing.T)
	}{
		{"pair", func(t *testing.T) {
			s.host.session = rtc.StartHost(s.host.config())
			s.wait(t, "code of the host", stepLimit, func() bool { return s.host.code != "" })
			s.guest.session = rtc.StartGuest(s.guest.config(), s.host.code)
			s.wait(t, "first link", stepLimit, func() bool {
				return s.host.connected(0, transfer.PeerNew) && s.guest.connected(0, transfer.PeerNew)
			})
		}},
		{"text", func(t *testing.T) {
			for _, p := range peers {
				if _, err := p.engine.AddText("text of the " + p.device + "\n\tção"); err != nil {
					t.Fatal(err)
				}
			}
			s.wait(t, "texts", stepLimit, func() bool {
				return s.host.arrived("text of the guest\n\tção") && s.guest.arrived("text of the host\n\tção")
			})
		}},
		{"folder", func(t *testing.T) {
			for _, p := range peers {
				add(p, "shared/a.txt", 1000)
				add(p, "shared/empty", 0)
				add(p, "shared/sub/b.bin", 300<<10)
				add(p, "shared/sub/deep/c.bin", 70<<10)
				p.engine.AddFolder(filepath.Join(p.sources, "shared"))
			}
			s.waitArrived(t, "existing files of the folders", stepLimit, want)
			for _, p := range peers {
				add(p, "shared/later/new.bin", 100<<10)
			}
			s.waitArrived(t, "later files of the folders", stepLimit, want)
		}},
		{"large files and a lost link", func(t *testing.T) {
			s.network.limit(size / 2)
			for _, p := range peers {
				add(p, "large.bin", size)
			}
			start := time.Now()
			for _, p := range peers {
				p.engine.AddFile(filepath.Join(p.sources, "large.bin"))
			}
			s.testCut(t, size)
			s.waitArrived(t, "large files", stepLimit+time.Duration(size>>20)*time.Second, want)
			took := time.Since(start)
			most := s.network.most()
			t.Logf("the new link carried at most %d bytes of content in one direction", most)
			if most >= size {
				t.Error("a file was sent again from its start")
			}
			t.Logf("%d MiB in each direction in %v, the lost link included: %.1f MiB/s in total",
				size>>20, took.Round(time.Millisecond), float64(2*size>>20)/took.Seconds())
		}},
		{"result", func(t *testing.T) {
			s.checkItems(t)
			for _, p := range peers {
				checkFiles(t, p, want[p])
			}
		}},
		{"end", func(t *testing.T) {
			s.guest.session.End()
			ended := rtc.SessionEnded{Outcome: rtc.OutcomeEnded}
			s.wait(t, "end of both sessions", stepLimit, func() bool { return s.host.end != nil && s.guest.end != nil })
			for _, p := range peers {
				p.close()
				if *p.end != ended {
					t.Errorf("the session of the %s ended with %+v", p.device, *p.end)
				}
				checkFiles(t, p, want[p])
			}
			s.checkItems(t)
		}},
	}
	for _, step := range steps {
		if !t.Run(step.name, step.run) {
			t.Fatalf("the steps after %q need it\n%s", step.name, s.lastEvents())
		}
	}
}

// testCut cuts the link while both large files are on their way, and checks that
// both sides return to each other and go on where they were.
//
// A device that has its third waits for the other one, and is held for that.
// But a held device gets no credits either, and without them it sends at most
// transfer.Window more. So it is held only when that is enough for the third of
// the other one. Half of the window is left as a margin.
func (s *scene) testCut(t *testing.T, size int64) {
	t.Helper()
	peers := []*peer{s.host, s.guest}
	large := func(p *peer) *item { return find(p.received, "large.bin") }
	needsCredit := func(p *peer) bool {
		sent := find(p.own, "large.bin")
		return sent == nil || sent.progress+transfer.Window/2 < size/3
	}
	from := map[*peer]int{}
	s.wait(t, "a third of both large files", stepLimit+time.Duration(size>>20)*time.Second, func() bool {
		ready := true
		for _, p := range peers {
			from[p] = len(p.links)
			if i := large(p); i == nil || i.progress < size/3 {
				ready = false
			} else if !needsCredit(p) {
				s.network.held(p.device).Store(true)
			}
		}
		return ready
	})
	s.network.cut()
	start := time.Now()
	s.wait(t, "link after the cut", stepLimit, func() bool {
		return s.host.connected(from[s.host], transfer.PeerReturned) && s.guest.connected(from[s.guest], transfer.PeerReturned)
	})
	t.Logf("connected again %v after the cut", time.Since(start).Round(time.Millisecond))
	s.wait(t, "first progress after the cut", stepLimit, func() bool {
		return large(s.host).resumedAt > 0 && large(s.guest).resumedAt > 0
	})

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range peers {
		states := p.linkStates(from[p])
		if states[0] != rtc.LinkReconnecting || slices.Contains(states, rtc.LinkWaiting) {
			t.Errorf("%s reported %v after the cut", p.device, states)
		}
		i := large(p)
		t.Logf("%s had %d bytes at the loss and went on with %d, links %v", p.device, i.interruptedAt, i.resumedAt, states)
		if i.interruptedAt == 0 || i.resumedAt < i.interruptedAt {
			t.Errorf("%s had %d bytes at the loss and went on with %d", p.device, i.interruptedAt, i.resumedAt)
		}
		if i.offers != 1 {
			t.Errorf("%s reported the offer of the large file %d times", p.device, i.offers)
		}
	}
}

// waitArrived waits until both sides regard all these files as finished.
func (s *scene) waitArrived(t *testing.T, what string, limit time.Duration, want map[*peer]map[string]file) {
	t.Helper()
	s.wait(t, what, limit, func() bool {
		for p, files := range want {
			for name := range files {
				if !p.arrived(name) {
					return false
				}
			}
		}
		return true
	})
}

// checkItems verifies that both engines list the same items as finished.
func (s *scene) checkItems(t *testing.T) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range []*peer{s.host, s.guest} {
		for _, problem := range p.problems {
			t.Errorf("problem of the %s: %s", p.device, problem)
		}
		sent := p.other().own
		if !maps.EqualFunc(p.received, sent, func(in, out *item) bool {
			return in.kind == out.kind && in.name == out.name && in.text == out.text && in.size == out.size
		}) {
			t.Errorf("the %s lists %d items, and its peer has sent %d that differ", p.device, len(p.received), len(sent))
		}
		for id, in := range p.received {
			if in.state != transfer.StateDone || in.savedAs != in.name {
				t.Errorf("%s received %s %q: %s %s, saved as %q", p.device, id, in.name, in.state, in.reason, in.savedAs)
			}
		}
		for id, out := range sent {
			if out.state != transfer.StateDelivered {
				t.Errorf("%s sent %s %q: %s %s", p.other().device, id, out.name, out.state, out.reason)
			}
		}
	}
}

// file is what two equal files have in common.
type file struct {
	size  int64
	mtime int64 // in milliseconds
	sum   string
}

// checkFiles verifies that the download folder of p holds these files and no
// other, and that nothing is left of the partial ones.
func checkFiles(t *testing.T, p *peer, want map[string]file) {
	t.Helper()
	const partial = ".drop-partial"
	got := map[string]file{}
	err := filepath.WalkDir(p.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() && d.Name() != partial {
			return err
		}
		if d.IsDir() {
			left, err := os.ReadDir(path)
			if err != nil {
				return err
			}
			for _, e := range left {
				t.Errorf("%s of the %s holds %s", partial, p.device, e.Name())
			}
			return fs.SkipDir
		}
		name, err := filepath.Rel(p.dir, path)
		if err != nil {
			return err
		}
		got[filepath.ToSlash(name)], err = readFile(path)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(got, want) {
		t.Errorf("the %s has the files\n%v\nand should have\n%v", p.device, got, want)
	}
}

// writeFile creates a file with content that depends on seed.
func writeFile(t *testing.T, path string, size int64, seed byte) file {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.CopyN(io.MultiWriter(f, sum), rand.NewChaCha8([32]byte{seed}), size); err != nil {
		t.Fatal(err)
	}
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	return file{size: size, mtime: info.ModTime().UnixMilli(), sum: hex.EncodeToString(sum.Sum(nil))}
}

func readFile(path string) (file, error) {
	f, err := os.Open(path)
	if err != nil {
		return file{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return file{}, err
	}
	sum := sha256.New()
	size, err := io.Copy(sum, f)
	return file{size: size, mtime: info.ModTime().UnixMilli(), sum: hex.EncodeToString(sum.Sum(nil))}, err
}

// checkNoGoroutinesLeft fails the test when goroutines are left after all
// cleanups that were registered later.
func checkNoGoroutinesLeft(t *testing.T) {
	t.Helper()
	before := runtime.NumGoroutine()
	t.Cleanup(func() {
		for deadline := time.Now().Add(30 * time.Second); runtime.NumGoroutine() > before; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				stacks := make([]byte, 1<<20)
				t.Errorf("%d goroutines before, %d after:\n%s", before, runtime.NumGoroutine(), stacks[:runtime.Stack(stacks, true)])
				return
			}
		}
	})
}
