package desktop

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"drop/internal/build"
	"drop/internal/config"
	"drop/internal/publicip"
	"drop/internal/rtc"
	"drop/internal/signaling"
	"drop/internal/text"
	"drop/internal/transfer"
)

const (
	// maxNameRunes is how much of a name the signaling server keeps.
	maxNameRunes = 40
	// quittingWait is how long the end of the app waits for the page to take
	// its last message.
	quittingWait = time.Second
	// logWait is how long the end of the feed waits for its last warnings.
	logWait = 250 * time.Millisecond
	// addressLimit is how long a session waits for the public address.
	addressLimit = 3 * time.Second
	// sessionEndLimit is how long the end of the app waits for the peer and the
	// server to learn of the end of the session.
	sessionEndLimit = 2 * time.Second
)

// newDesktopInfo returns what desktopInfo says about the program and the
// computer. The caller adds the window, the download folder and the menu entry.
func newDesktopInfo(server config.Server) desktopInfoEvent {
	name, err := os.Hostname()
	if err != nil || name == "" {
		name = "Drop" // as config.Store.DeviceName does
	}
	return desktopInfoEvent{
		Platform:     runtime.GOOS,
		Version:      build.Version,
		ComputerName: name,
		SiteOrigin:   server.Origin(),
	}
}

// startFeed starts the engine and serves its feed at /feed of mux. It sets the
// ends of both.
func (a *app) startFeed(mux *http.ServeMux, cfg feedConfig) *feed {
	cfg.log, cfg.quit, cfg.fail = a.log, a.quit, a.fail
	f := newFeed(cfg)
	f.start()
	a.atEnd(func(e *ends) {
		e.closePage, e.endSession, e.closeEngine, e.saveTotals = f.closePage, f.leaveSession, f.closeEngines, f.saveTotals
	})
	mux.Handle("GET /feed", f)
	return f
}

// newFeed returns a feed with the stored values. It runs after start.
func newFeed(cfg feedConfig) *feed {
	if cfg.pageChanged == nil {
		cfg.pageChanged = func(bool) {}
	}
	f := &feed{
		cfg:        cfg,
		writeLimit: writeLimit, jobLimit: jobLimit, folderLimit: folderLimit, addressLimit: addressLimit,
		maxWaiting: maxWaiting,
		ready:      make(chan struct{}, 1),
		done:       make(chan struct{}),
		warnings:   make(chan warning, maxWarnings),
		logged:     make(chan struct{}),
		saves:      worker{ctx: context.Background()}, // also while the app ends
	}
	f.actions, f.cancelActions = context.WithCancel(context.Background())
	f.system.ctx = f.actions
	f.connections, f.closeConnections = context.WithCancel(context.Background())
	stored := cfg.store.Config()
	f.deviceID = stored.DeviceID
	f.state = newState(time.Now, f.countFile)
	f.state.info = cfg.info
	f.state.values.Values = stored.Desktop.PageValues
	f.state.settings = newSettings(stored.Desktop.AutoDownload, stored.DeviceName)
	f.visits = stored.Desktop.Program
	f.state.reminder = f.visits.ReminderDue()
	f.state.setStats(stored.TransferStats)
	return f
}

func (f *feed) start() {
	f.startEngine()
	go f.logWarnings()
	go f.loop()
}

// countStart counts a start that shows the page. When the donation reminder
// becomes due with it, a page that is connected already gets it too.
func (f *feed) countStart() {
	f.do(func() {
		f.visits.CountStart()
		f.save(func(cfg *config.Config) { cfg.Desktop.CountStart() })
		if f.visits.ReminderDue() && !f.state.reminder {
			f.state.reminder = true
			f.send(reminderEvent{})
		}
	})
}

// startEngine starts an engine with the number of the current state.
func (f *feed) startEngine() {
	number := f.state.engine
	f.session = nil
	f.engine = transfer.NewEngine(transfer.Config{
		DeviceID:     f.deviceID,
		Sink:         engineSink{f.cfg.sink, number},
		AutoDownload: f.state.settings.AutoDownload,
		OnEvent:      func(event transfer.Event) { f.do(func() { f.onEvent(number, event) }) },
		OnPanic:      f.panicked,
	})
}

// panicked ends the app because of a panic of an engine or a session, whose
// goroutine calls it.
func (f *feed) panicked(value any) {
	err, ok := value.(error)
	if !ok {
		err = fmt.Errorf("%v", value)
	}
	f.cfg.fail(text.ErrStopped, fmt.Errorf("panic: %w", err))
	f.cfg.log.Error("panic", "stack", string(debug.Stack()))
}

// closeEngine closes the engine in the background, because it can wait for a
// disk. Its session has ended or is ending.
func (f *feed) closeEngine() {
	engine, session, number := f.engine, f.session, f.state.engine
	f.engines.Go(func() {
		if session != nil {
			<-session.Done()
		}
		engine.Close()
		f.do(func() { f.state.engineClosed(number) })
	})
}

// onEvent takes an event of the engine with this number, or of its session.
func (f *feed) onEvent(engine int, event any) {
	if server, ok := event.(rtc.Server); ok && server.State == rtc.ServerConnected {
		link := ""
		if config.UpdateAvailable(server.ClientVersion) {
			link = f.cfg.server.AppDownloadLink(runtime.GOOS)
		}
		f.changeInfo(func(info *desktopInfoEvent) { info.UpdateLink = link })
	}
	f.send(f.state.apply(engine, event)...)
}

// changeInfo sends desktopInfo when change made it another one.
func (f *feed) changeInfo(change func(*desktopInfoEvent)) {
	before := f.state.info
	change(&f.state.info)
	if f.state.info != before {
		f.send(f.state.info)
	}
}

// countFile adds a file that was transferred completely to the stored totals.
func (f *feed) countFile(own bool, size int64) {
	f.store(func() error {
		if own {
			f.cfg.store.AddUpload(size)
		} else {
			f.cfg.store.AddDownload(size)
		}
		return nil
	})
}

// addFile offers a file.
func (f *feed) addFile(path string) {
	f.do(func() { f.engine.AddFile(path) })
}

// addFolder offers the files of a folder and follows it.
func (f *feed) addFolder(path string) {
	f.do(func() { f.send(f.state.addFolder(f.engine.AddFolder(path), path)) })
}

// setDownloads makes dir the download folder and stores the choice. chosen is
// false for the folder of the system, and usable tells whether files can be
// stored in dir. change makes the sink use dir; it runs while there is no
// session, and must not wait for anything. With a session, setDownloads changes
// nothing and returns errInSession. The loop must not call it.
func (f *feed) setDownloads(dir string, chosen, usable bool, change func()) error {
	err := context.Canceled // the app has ended
	f.wait(func() {
		if f.inSession() {
			err = errInSession
			return
		}
		err = nil
		change()
		f.changeInfo(func(info *desktopInfoEvent) {
			info.DownloadDir, info.DownloadDirSet, info.DownloadDirOK = dir, chosen, usable
		})
		f.save(func(cfg *config.Config) {
			cfg.DownloadDir = ""
			if chosen {
				cfg.DownloadDir = dir
			}
		})
	})
	return err
}

// inSession reports whether a session runs or is about to start.
func (f *feed) inSession() bool { return f.cancelStart != nil || f.state.inSession() }

// prepareSession checks the download folder and then starts a session. code is
// empty for a host.
func (f *feed) prepareSession(p *page, command feedMessage, role, code string) (refused string) {
	if f.inSession() {
		return reasonState
	}
	ctx, cancel := context.WithTimeout(f.actions, f.folderLimit)
	f.cancelStart = cancel
	f.starts++
	start, earlier := f.starts, f.session
	go func() {
		err := runUntil(ctx, f.cfg.prepareDownloads)
		if earlier != nil {
			<-earlier.Done() // It has given its last event.
		}
		f.do(func() {
			cancel()
			if f.starts != start {
				return // It was ended, and another one may be under way.
			}
			f.cancelStart = nil
			f.changeInfo(func(info *desktopInfoEvent) { info.DownloadDirOK = err == nil })
			if err == nil {
				f.startSession(role, code)
				return
			}
			f.warn("download folder", "err", text.ErrorDetail(err))
			if f.page == p {
				f.send(commandFailedEvent{Command: command.messageType(), Reason: reasonFolder})
			}
		})
	}()
	return ""
}

func (f *feed) startSession(role, code string) {
	f.send(f.state.startSession(role, code))
	cfg := rtc.Config{URL: f.cfg.server.URL, Engine: f.engine, Hello: f.hello, OnPanic: f.panicked}
	if role == signaling.RoleHost {
		f.session = rtc.StartHost(cfg)
	} else {
		f.session = rtc.StartGuest(cfg, code)
	}
}

// endStart keeps a session that is about to start from starting.
func (f *feed) endStart() {
	if f.cancelStart != nil {
		f.cancelStart()
		f.cancelStart = nil
		f.starts++
	}
}

// endSession ends the session for its user, or keeps it from starting.
func (f *feed) endSession() {
	f.endStart()
	if f.state.inSession() {
		f.session.End()
	}
}

// hello returns what this device tells the signaling server on its next
// connection.
func (f *feed) hello(ctx context.Context) signaling.Hello {
	lookup, cancel := context.WithTimeout(ctx, f.addressLimit)
	defer cancel()
	hello := signaling.Hello{
		Kind:       signaling.KindDesktop,
		Version:    build.Version,
		DeviceID:   f.deviceID,
		PublicIPv4: publicip.Lookup(lookup, f.cfg.addressService),
	}
	f.wait(func() {
		name := []rune(cmp.Or(strings.TrimSpace(f.state.settings.Name), f.state.info.ComputerName))
		// A long name would make the message too large for the server.
		hello.Name = string(name[:min(len(name), maxNameRunes)])
	})
	return hello
}

// closePage cancels an open dialog and all actions, and tells the page that the
// app ends. No page can connect afterwards.
func (f *feed) closePage() {
	f.cancelActions()
	var last *page
	f.wait(func() {
		f.ending = true
		f.endStart()
		if last = f.page; last != nil {
			last.finish(quittingEvent{})
			f.disconnect(last)
		}
	})
	if last == nil {
		return
	}
	select {
	case <-last.written:
	case <-time.After(quittingWait):
	}
}

// leaveSession ends the session and waits until the peer and the server know it,
// but not longer than sessionEndLimit.
func (f *feed) leaveSession() {
	var session *rtc.Session
	f.wait(func() {
		f.endSession()
		session = f.session
	})
	if session == nil {
		return
	}
	select {
	case <-session.Done():
	case <-time.After(sessionEndLimit):
	}
}

// closeEngines closes the engine and waits for it and for those that a clear is
// still closing.
func (f *feed) closeEngines() {
	f.wait(f.closeEngine)
	f.engines.Wait()
}

// saveTotals writes what is still to be stored and ends the loop. It may run
// while closeEngines still waits.
func (f *feed) saveTotals() {
	f.do(func() {
		f.store(f.cfg.store.Flush)
		// The last job ends the loop.
		f.enqueue(&f.saves, job{
			run:  func(context.Context) error { return nil },
			done: func(error) { f.stop = true },
		})
	})
	<-f.done
	f.closeConnections()
	f.pages.Wait()
	select {
	case <-f.logged:
	case <-time.After(logWait):
	}
}
