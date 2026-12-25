package transfer

import (
	"errors"
	"io"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/fsnotify/fsnotify"
)

// panicSink panics in one of its methods.
type panicSink struct {
	*memSink
	at string
}

func (s panicSink) Find(c Content) (StoredFile, bool) {
	if s.at == "Find" {
		panic("Find")
	}
	return s.memSink.Find(c)
}

func (s panicSink) Write(id string, data []byte) error {
	if s.at == "Write" {
		panic("Write")
	}
	return s.memSink.Write(id, data)
}

// panicSource panics when it is opened.
type panicSource struct{ *testSource }

func (panicSource) Open(int64) (io.ReadCloser, error) { panic("Open") }

func panicAt(method string) func(*Config) {
	return func(cfg *Config) { cfg.Sink = panicSink{cfg.Sink.(*memSink), method} }
}

// offerFile makes the peer offer a file, which the lookup worker looks up.
func offerFile(_ *engineTest, p *scriptPeer) { p.tell(fileOffer("1", "a", testBytes(10))) }

// watchPhotos adds a folder with one file and waits until that has settled.
func watchPhotos(et *engineTest, _ *scriptPeer) {
	et.engine.AddFolder(tree(et.T, "a"))
	time.Sleep(noticeTime)
}

// A panic of any goroutine is reported once, and the engine then ends without
// another event. The bubble fails when Close hangs or a goroutine is left.
func TestPanicIsReported(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*Config)
		run    func(et *engineTest, p *scriptPeer)
		want   string
	}{
		"command in the loop": {
			run:  func(et *engineTest, _ *scriptPeer) { et.engine.do(func() { panic("loop") }) },
			want: "loop",
		},
		"OnEvent": {
			change: func(cfg *Config) {
				log := cfg.OnEvent
				cfg.OnEvent = func(event Event) {
					if _, ok := event.(OwnItem); ok {
						panic("OnEvent")
					}
					log(event)
				}
			},
			run:  func(et *engineTest, _ *scriptPeer) { et.engine.AddSource(newTestSource("own", nil)) },
			want: "OnEvent",
		},
		"send worker": {
			run: func(et *engineTest, p *scriptPeer) {
				p.pull(et.addSource(panicSource{newTestSource("own", testBytes(10))}).ID, 0, 1)
			},
			want: "Open",
		},
		"receive worker": {
			change: panicAt("Write"),
			run: func(et *engineTest, p *scriptPeer) {
				offerAndPull(et, p, 1, fileOffer("1", "a", testBytes(10)))
				p.send(1, testBytes(10), 10) // one frame, because the panic ends the link
			},
			want: "Write",
		},
		"lookup worker": {change: panicAt("Find"), run: offerFile, want: "Find"},
		"lookup worker while the send worker waits for the window": {
			change: panicAt("Find"),
			run: func(et *engineTest, p *scriptPeer) {
				p.pull(et.addSource(newTestSource("own", testBytes(2*Window))).ID, 0, 1)
				synctest.Wait()
				offerFile(et, p)
			},
			want: "Find",
		},
		"lookup worker while a folder is watched": {
			change: func(cfg *Config) { panicAt("Find")(cfg); pollFolders(cfg) },
			run: func(et *engineTest, p *scriptPeer) {
				watchPhotos(et, p)
				offerFile(et, p)
			},
			want: "Find",
		},
		"watcher": {
			change: func(cfg *Config) {
				cfg.watch = func(c *WatcherConfig) {
					c.Poll = true
					c.Report = func(WatchEvent) { panic("Report") }
				}
			},
			run:  watchPhotos,
			want: "Report",
		},
		"any other goroutine": {
			run:  func(et *engineTest, _ *scriptPeer) { et.engine.launch(func() { panic("other") }) },
			want: "other",
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				panics := make(chan any, 10)
				var et *engineTest
				change := []func(*Config){func(cfg *Config) {
					cfg.OnPanic = func(value any) {
						et.engine.Bye() // allowed, and without effect
						et.takeLogged()
						panics <- value
					}
				}}
				if tt.change != nil {
					change = append(change, tt.change)
				}
				et = newEngineTest(t, change...)
				p := et.handshake()
				tt.run(et, p)
				if got := <-panics; got != tt.want {
					t.Errorf("reported %v, want %s", got, tt.want)
				}
				p.expectServed(ErrClosed)
				et.engine.AddSource(newTestSource("late", nil))
				et.connect().expectServed(ErrClosed)
				et.engine.Close()
				et.expectEvents()
				if len(panics) > 0 {
					t.Errorf("reported %v too", <-panics)
				}
			})
		})
	}
}

// Only the first of two panics is reported, and Close waits for both goroutines.
func TestSecondPanic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		panics := make(chan any, 10)
		et := newEngineTest(t, func(cfg *Config) { cfg.OnPanic = func(value any) { panics <- value } })
		second := make(chan struct{})
		et.engine.launch(func() { <-second; panic("second") })
		et.engine.do(func() { panic("first") })
		synctest.Wait()
		close(second)
		et.engine.Close()
		if got := <-panics; got != "first" || len(panics) > 0 {
			t.Errorf("reported %v and %d more", got, len(panics))
		}
	})
}

// Two goroutines panic at the same moment: while OnPanic runs for one of them,
// the other one has to wait without a report. This runs on the real clock, because
// a bubble cannot tell that a goroutine waits for a lock.
func TestTwoPanicsAtOnce(t *testing.T) {
	panics := make(chan any, 10)
	et := newEngineTest(t, func(cfg *Config) {
		cfg.OnPanic = func(value any) {
			panics <- value
			time.Sleep(50 * time.Millisecond)
		}
	})
	start := make(chan struct{})
	for _, value := range []string{"one", "another"} {
		et.engine.launch(func() { <-start; panic(value) })
	}
	close(start)
	et.engine.Close()
	if len(panics) != 1 {
		t.Errorf("%d reports, want one", len(panics))
	}
}

// The loop panics while the lookup worker starts a watcher, which then belongs
// to nobody. The bubble fails when it still runs at the end.
func TestPanicWhileAFolderIsStarted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var et *engineTest
		et = newEngineTest(t, func(cfg *Config) {
			cfg.OnPanic = func(any) {}
			cfg.watch = func(c *WatcherConfig) {
				c.newNotify = func() (*fsnotify.Watcher, error) {
					et.engine.do(func() { panic("loop") })
					<-et.engine.done
					return nil, errors.New("no fsnotify")
				}
			}
		})
		et.engine.AddFolder(tree(t, "a"))
		synctest.Wait() // A closing engine would ignore the command that panics.
		et.engine.Close()
	})
}

// Without fsnotify, collect panics when it looks at it.
func TestPanicOfCollect(t *testing.T) {
	panics := make(chan any, 10)
	w, err := NewWatcher(WatcherConfig{
		Path:      filepath.Dir(writeSource(t, nil)),
		Report:    func(WatchEvent) {},
		onPanic:   func(value any) { panics <- value },
		newNotify: func() (*fsnotify.Watcher, error) { return nil, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := (<-panics).(error); !ok {
		t.Error("reported no error of the runtime")
	}
	w.Close()
}

func TestPanicGuard(t *testing.T) {
	run := func(onPanic func(any)) (escaped any) {
		defer func() { escaped = recover() }()
		func() {
			defer guard(onPanic)
			panic("boom")
		}()
		return nil
	}
	var reported any
	if escaped := run(func(value any) { reported = value }); escaped != nil || reported != "boom" {
		t.Errorf("reported %v, escaped %v", reported, escaped)
	}
	if escaped := run(nil); escaped != "boom" {
		t.Errorf("without a hook, %v escaped", escaped)
	}
}
