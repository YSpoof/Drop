package desktop

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"drop/internal/config"
	"drop/internal/rtc"
	"drop/internal/signaling"
	"drop/internal/transfer"
)

// attachedInTime connects a page while something hangs without end, so that a
// state that waits for it never comes. The page gives up after one second. Only
// the loop is on the way, without a worker or a disk, so an attempt takes a few
// milliseconds. The fastest of some attempts counts, because other programs can
// keep this computer from running the test for longer.
func (ft *feedTest) attachedInTime() *testPage {
	ft.Helper()
	const pageLimit = time.Second
	fastest := time.Duration(1<<63 - 1)
	for range 5 {
		start := time.Now()
		p := ft.open()
		p.want(resetEvent{})
		fastest = min(fastest, time.Since(start))
		until[resetEndEvent](p, nil)
		if fastest < pageLimit {
			return p
		}
	}
	ft.Fatalf("the state came after %v", fastest)
	return nil
}

// "stop", "end" and "openDownloads" work while a dialog is open.
func TestFeedWhileADialogIsOpen(t *testing.T) {
	opened, closed := make(chan struct{}, 1), make(chan struct{})
	opener := make(chan struct{}, 1)
	edit := withSignaling(t)
	ft := startFeed(t, func(ft *feedTest) {
		edit(ft)
		ft.cfg.pickFiles = func(ctx context.Context) error {
			opened <- struct{}{}
			<-ctx.Done()
			close(closed)
			return ctx.Err()
		}
		ft.cfg.openDownloads = func(context.Context, string) error { opener <- struct{}{}; return nil }
	})
	p := ft.attached()
	ids := ft.offered(p, memFile{"a.txt", "abc"})
	p.send(hostCommand{})
	until[codeEvent](p, nil)
	p.send(pickFilesCommand{})
	receive(t, "dialog", opened)
	p = ft.attachedInTime()
	p.refuses(pickFilesCommand{}, reasonBusy)
	p.refuses(pickFolderCommand{}, reasonBusy)

	p.send(openDownloadsCommand{})
	receive(t, "file manager", opener)
	p.send(pullCommand{IDs: ids}, stopCommand{IDs: ids})
	p.want(received(ids[0], transfer.StatePulled), received(ids[0], transfer.StateAvailable))
	p.send(endCommand{})
	p.want(sessionEndedEvent{Outcome: rtc.OutcomeEnded})
	select {
	case <-closed:
		t.Error("the dialog was closed")
	default:
	}
	// Scenario "Window closed with an open dialog".
	ft.end()
	receive(t, "closed dialog", closed)
}

// "stop" and "end" work while a job of the worker hangs.
func TestFeedWhileAJobHangs(t *testing.T) {
	hanging, release := make(chan struct{}), make(chan struct{})
	edit := withSignaling(t)
	ft := startFeed(t, func(ft *feedTest) {
		edit(ft)
		ft.jobLimit = time.Hour // so that nothing that waits for the job can pass
		ft.cfg.openDownloads = func(context.Context, string) error {
			close(hanging)
			<-release // also after the end of its context
			return nil
		}
	})
	defer close(release)
	p := ft.attached()
	ids := ft.offered(p, memFile{"a.txt", "abc"})
	p.send(hostCommand{})
	until[codeEvent](p, nil)
	p.send(openDownloadsCommand{})
	receive(t, "job", hanging)
	p = ft.attachedInTime()
	p.send(pullCommand{IDs: ids}, stopCommand{IDs: ids})
	p.want(received(ids[0], transfer.StatePulled), received(ids[0], transfer.StateAvailable))
	p.send(setNameCommand{Name: "Ana"})
	p.want(settingsEvent{Name: "Ana"})
	p.send(endCommand{})
	p.want(sessionEndedEvent{Outcome: rtc.OutcomeEnded})

	// The end of the app leaves the job behind and stores what waits after it.
	ft.end()
	if name := ft.stored().DeviceName; name != "Ana" {
		t.Errorf("stored name = %q", name)
	}
}

func TestFeedAfterItsEnd(t *testing.T) {
	ft := startFeed(t, nil)
	p := ft.attached()
	ft.closePage()
	p.want(quittingEvent{})
	p.wantClosed()
	late := ft.open()
	late.want(quittingEvent{})
	late.wantClosed()
	ft.end()
	if ft.do(func() {}) || ft.wait(func() {}) {
		t.Error("the loop still runs")
	}
}

// holdStore makes every use of the configuration wait until release is called.
func (ft *feedTest) holdStore() (release func()) {
	ft.Helper()
	held, released, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		_ = ft.cfg.store.Update(func(*config.Config) {
			close(held)
			<-released
		})
	}()
	receive(ft.T, "the configuration", held)
	return func() {
		close(released)
		<-done
	}
}

// Saves have a worker of their own: the disk of the configuration delays nothing
// that the user asks of the system.
func TestFeedWhileASaveHangs(t *testing.T) {
	opened, read := make(chan struct{}, 1), make(chan int64, 1)
	edit := withSignaling(t)
	ft := startFeed(t, func(ft *feedTest) {
		edit(ft)
		ft.jobLimit = time.Hour
		ft.cfg.openDownloads = func(context.Context, string) error { opened <- struct{}{}; return nil }
		ft.cfg.dropped = func(_ context.Context, batch int64, _ int) []int { read <- batch; return nil }
	})
	p := ft.attached()
	release := ft.holdStore()
	p.send(setNameCommand{Name: "Ana"}, setAutoDownloadCommand{On: true}, resetStatsCommand{})
	p.want(settingsEvent{Name: "Ana"}, settingsEvent{Name: "Ana", AutoDownload: true})
	want(t, p.sync())
	ft.emit(downloaded("a")...)

	p.send(openDownloadsCommand{}, droppedCommand{Batch: 7, Count: 1})
	receive(t, "file manager", opened)
	receive(t, "batch", read)
	until[dropResultEvent](p, nil)
	p = ft.attachedInTime()
	p.send(hostCommand{}) // hello has the name without the store
	until[codeEvent](p, nil)
	p.send(endCommand{})
	until[sessionEndedEvent](p, nil)

	release()
	ft.end()
	stored := ft.stored()
	if stored.DeviceName != "Ana" || !stored.Desktop.AutoDownload ||
		stored.TransferStats != (config.TransferStats{DownloadFiles: 1, DownloadBytes: 10}) {
		t.Errorf("stored = %+v", stored)
	}
}

// Drops have no limit in total, and no save waits for them.
func TestFeedSavesWhileADropHangs(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	ft := startFeed(t, func(ft *feedTest) {
		ft.cfg.dropped = func(context.Context, int64, int) []int {
			close(started)
			<-release
			return nil
		}
	})
	defer close(release)
	p := ft.attached()
	p.send(droppedCommand{Batch: 7, Count: 1}, setNameCommand{Name: "Ana"})
	receive(t, "drop", started)
	eventually(t, "stored name", func() bool { return ft.stored().DeviceName == "Ana" })
}

// blockedLog is a log on a disk that hangs until release is closed.
type blockedLog struct {
	logBuffer
	writing chan struct{} // holds a value once a record is being written
	release chan struct{}
}

func (b *blockedLog) Write(p []byte) (int, error) {
	wake(b.writing)
	<-b.release
	return b.logBuffer.Write(p)
}

// Saves that fail are logged and not answered, and the loop does not wait for
// the log.
func TestFeedWhileTheLogHangs(t *testing.T) {
	const saves = 3 * maxWarnings
	log := &blockedLog{writing: make(chan struct{}, 1), release: make(chan struct{})}
	checkGoroutines(t)
	// The directory of the configuration cannot be created below a file.
	ft := startFeedIn(t, filepath.Join(writeFile(t, "file", ""), "Drop"), t.TempDir(), func(ft *feedTest) {
		ft.cfg.log = slog.New(slog.NewTextHandler(log, nil))
	})
	p := ft.attached()
	for range saves {
		p.send(setNameCommand{Name: "Ana"})
		p.want(settingsEvent{Name: "Ana"})
	}
	receive(t, "record", log.writing)
	eventually(t, "all saves", func() (idle bool) {
		ft.wait(func() { idle = !ft.saves.working })
		return idle
	})
	p = ft.attachedInTime()
	want(t, p.sync())

	close(log.release)
	eventually(t, "the waiting records", func() bool { return len(ft.warnings) == 0 })
	p.send(setNameCommand{Name: "Bia"})
	p.want(settingsEvent{Name: "Bia"})
	ft.end()
	records := log.String()
	lost := 0
	for _, match := range regexp.MustCompile(`lost=(\d+)`).FindAllStringSubmatch(records, -1) {
		n, _ := strconv.Atoi(match[1])
		lost += n
	}
	written := strings.Count(records, "configuration not saved")
	// Bia and the last flush came after the others.
	if lost == 0 || written+lost != saves+2 {
		t.Errorf("%d records and %d lost ones of %d", written, lost, saves+2)
	}
}

// Design D2: when the time for the end is over, the totals are saved although an
// engine is still closing.
func TestFeedTotalsWhileAnEngineHangs(t *testing.T) {
	sink := slowSink{newTestSink(t), make(chan struct{}), make(chan struct{})}
	ft := startFeed(t, func(ft *feedTest) {
		ft.cfg.sink = sink
		ft.state.settings.AutoDownload = true
		// The store would write the totals itself after a second.
		ft.cfg.store = config.Open(config.Options{
			Dir: ft.configDir, Home: ft.configDir, AfterFunc: func(time.Duration, func()) {},
		})
	})
	ft.emit(downloaded("a")...)
	unlink := ft.linkTo(memFile{"b.txt", "abc"})
	receive(t, "the final step", sink.finishing)
	unlink()

	ft.over = true
	limit, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if (ends{closePage: ft.closePage, endSession: ft.leaveSession, closeEngine: ft.closeEngines, saveTotals: ft.saveTotals}).run(limit) {
		t.Error("the end did not wait for the engine")
	}
	receive(t, "end of the feed", ft.done)
	if got := ft.stored().TransferStats; got != (config.TransferStats{DownloadFiles: 1, DownloadBytes: 10}) {
		t.Errorf("totals = %+v", got)
	}
	close(sink.release)
	ft.engines.Wait()
	ft.srv.Shutdown(t.Context())
}

func TestFeedEndDuringTheLookupOfTheAddress(t *testing.T) {
	asked, left := make(chan struct{}, 1), make(chan struct{}, 1)
	service := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		asked <- struct{}{}
		<-r.Context().Done()
		left <- struct{}{}
	}))
	t.Cleanup(service.Close)
	edit := withSignaling(t)
	p := startFeed(t, func(ft *feedTest) {
		edit(ft)
		ft.cfg.addressService = service.URL
	}).attached()
	p.send(hostCommand{})
	p.want(sessionStartedEvent{Role: signaling.RoleHost})
	receive(t, "request", asked)
	start := time.Now()
	p.send(endCommand{})
	p.want(sessionEndedEvent{Outcome: rtc.OutcomeEnded})
	if took := time.Since(start); took >= addressLimit {
		t.Errorf("the end waited for the lookup: %v", took)
	}
	receive(t, "end of the request", left)
}

// The check of the folder for a session that was ended runs into its limit, and
// its result comes when the next session is about to start.
func TestFeedStartEndedAtItsLimit(t *testing.T) {
	passed, checked := make(chan struct{}), make(chan error)
	checks := 0
	ft := startFeed(t, func(ft *feedTest) {
		ft.folderLimit = 20 * time.Millisecond
	})
	first := func(ctx context.Context) error {
		<-ctx.Done()
		close(passed)
		return ctx.Err()
	}
	second := func(context.Context) error {
		checks++
		return <-checked
	}
	p := ft.attached()
	ft.wait(func() {
		ft.cfg.prepareDownloads = first
		ft.prepareSession(ft.page, hostCommand{}, signaling.RoleHost, "")
		<-passed
		eventually(t, "waiting result", func() bool {
			ft.mu.Lock()
			defer ft.mu.Unlock()
			return len(ft.calls) > 0
		})
		ft.endSession()
		ft.folderLimit, ft.cfg.prepareDownloads = time.Hour, second
		ft.prepareSession(ft.page, joinCommand{Code: "4821"}, signaling.RoleGuest, "4821")
	})
	want(t, p.sync())
	p.refuses(hostCommand{}, reasonState)
	checked <- nil
	p.want(sessionStartedEvent{Role: signaling.RoleGuest, Code: "4821"})
	if checks != 1 {
		t.Errorf("%d checks", checks)
	}
}
