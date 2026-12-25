package transfer

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A folder takes the place of an added file while the file is sent. That is
// reported, whatever is in the folder, and the engine still closes. This runs on
// the real clock, because fsnotify does not work in a bubble.
func TestChangedFileBecomesAFolder(t *testing.T) {
	for name, files := range map[string][]string{
		"with files": {"a", "b", "c"}, "empty": nil, "only hidden files": {".a"},
	} {
		t.Run(name, func(t *testing.T) { testChangedFileBecomesAFolder(t, files) })
	}
}

func testChangedFileBecomesAFolder(t *testing.T, files []string) {
	path := filepath.Join(t.TempDir(), "file")
	write(t, path, string(testBytes(2*Window)))
	receiver := newMemSink()
	receiver.writes.close() // so that the file stays in the middle of its transfer
	receiving, problems := make(chan struct{}, 1), make(chan AddedProblem, 1)
	p := newRealPair(t, 0, [2]Sink{newMemSink(), receiver}, func(cfg *Config) {
		show := cfg.OnEvent
		cfg.OnEvent = func(event Event) {
			switch event := event.(type) {
			case ReceivedState:
				if event.State == StateReceiving {
					receiving <- struct{}{}
				}
			case AddedProblem:
				problems <- event
			}
			show(event)
		}
	})
	addedID := p.engines[0].AddFile(path)
	<-receiving
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	mkdir(t, path)
	for _, name := range files {
		write(t, filepath.Join(path, name), name)
	}
	receiver.writes.open()

	select {
	case problem := <-problems:
		if want := (AddedProblem{AddedID: addedID, Path: path, Reason: ReasonRead}); problem != want {
			t.Errorf("problem %+v, want %+v", problem, want)
		}
	case <-time.After(10 * settleTime):
		t.Error("the folder is not reported")
	}
	closed := make(chan struct{})
	go func() {
		p.engines[0].Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(10 * settleTime):
		t.Fatal("the engine does not close")
	}
	p.close()
}
