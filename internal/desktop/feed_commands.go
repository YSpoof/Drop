package desktop

// The commands of the page, and the workers that do what can wait.

import (
	"context"
	"errors"
	"io/fs"
	"time"

	"drop/internal/config"
	"drop/internal/signaling"
	"drop/internal/text"
)

// answer tells the page that sent a command why it failed, if it did. A page
// that connected later does not know the command.
func (f *feed) answer(p *page, command feedMessage, err error) {
	if err == nil || f.page != p {
		return
	}
	f.warn("command failed", "command", command.messageType(), "err", text.ErrorDetail(err))
	reason := reasonSystem
	switch {
	case errors.Is(err, errInSession):
		reason = reasonState
	case errors.Is(err, errGone):
		reason = reasonGone
	}
	f.send(commandFailedEvent{Command: command.messageType(), Reason: reason})
}

// run carries out a command of the active page, or hands it to the worker. It
// returns the reason when the command is refused at once.
func (f *feed) run(p *page, command feedMessage) (refused string) {
	s := f.state
	switch c := command.(type) {
	case hostCommand:
		return f.prepareSession(p, c, signaling.RoleHost, "")
	case joinCommand:
		return f.prepareSession(p, c, signaling.RoleGuest, c.Code)
	case endCommand:
		f.endSession()
	case clearCommand:
		if f.inSession() {
			return reasonState
		}
		f.closeEngine()
		f.send(s.clear()...)
		f.startEngine()

	case addTextCommand:
		if _, err := f.engine.AddText(c.Text); err != nil {
			return reasonText
		}
	case removeCommand:
		f.send(s.removeFolders(c.IDs)...)
		for _, id := range c.IDs {
			f.engine.Remove(id)
		}
	case pullCommand:
		f.engine.Pull(c.IDs...)
	case stopCommand:
		f.engine.Stop(c.IDs...)
	case dismissCommand:
		f.engine.Dismiss(c.IDs...)

	case setAutoDownloadCommand:
		s.settings.AutoDownload = c.On
		f.send(s.settings)
		f.engine.SetAutoDownload(c.On)
		f.save(func(cfg *config.Config) { cfg.Desktop.AutoDownload = c.On })
	case setNameCommand:
		s.settings = newSettings(s.settings.AutoDownload, c.Name)
		name := s.settings.Name
		f.send(s.settings)
		f.save(func(cfg *config.Config) { cfg.DeviceName = name })
	case setPageValueCommand:
		known := config.Desktop{PageValues: s.values.Values}
		if !known.SetPageValue(c.Key, c.Value) {
			return reasonInvalid
		}
		s.values.Values = known.PageValues
		f.save(func(cfg *config.Config) { cfg.Desktop.SetPageValue(c.Key, c.Value) })
	case resetStatsCommand:
		s.setStats(config.TransferStats{})
		f.save(func(cfg *config.Config) { cfg.TransferStats = config.TransferStats{} })
	case closeReminderCommand:
		f.visits.CloseReminder()
		s.reminder = false
		f.save(func(cfg *config.Config) { cfg.Desktop.CloseReminder() })

	case pickFilesCommand:
		return f.openDialog(p, c, f.cfg.pickFiles)
	case pickFolderCommand:
		return f.openDialog(p, c, f.cfg.pickFolder)
	case pickDownloadDirCommand:
		if f.inSession() {
			return reasonState
		}
		return f.openDialog(p, c, f.cfg.pickDownloadDir)
	case resetDownloadDirCommand:
		if f.inSession() {
			return reasonState
		}
		f.act(p, c, f.cfg.resetDownloadDir)

	case droppedCommand:
		var refused []int
		f.enqueue(&f.system, job{
			page: p,
			run: func(ctx context.Context) error {
				refused = f.cfg.dropped(ctx, c.Batch, c.Count)
				return nil
			},
			done: func(err error) {
				if err == nil && f.page == p {
					f.send(dropResultEvent{Batch: c.Batch, Refused: refused})
				}
			},
		})
	case showInFolderCommand:
		dir, path, ok := s.savedFile(c.ID)
		if !ok {
			return reasonGone
		}
		f.act(p, c, func(ctx context.Context) error {
			err := f.cfg.showInFolder(ctx, dir, path)
			if errors.Is(err, fs.ErrNotExist) {
				return errGone
			}
			return err
		})
	case openDownloadsCommand:
		dir := s.info.DownloadDir
		f.act(p, c, func(ctx context.Context) error { return f.cfg.openDownloads(ctx, dir) })
	case openLinkCommand:
		f.act(p, c, func(ctx context.Context) error { return f.cfg.openLink(ctx, c.URL) })
	case setMenuEntryCommand:
		if f.cfg.setMenuEntry == nil {
			return reasonUnsupported
		}
		f.enqueue(&f.system, job{
			limit: f.jobLimit,
			run:   func(ctx context.Context) error { return f.cfg.setMenuEntry(ctx, c.On) },
			done: func(err error) {
				f.answer(p, c, err)
				if err == nil {
					s.info.MenuEntry = &c.On
					f.send(s.info)
				}
			},
		})
	case raiseCommand:
		if f.cfg.raise != nil {
			f.act(p, c, f.cfg.raise)
		}
	case quitCommand:
		f.cfg.quit()
	}
	return ""
}

// openDialog opens a dialog beside the worker, because it can stay open for
// minutes.
func (f *feed) openDialog(p *page, command feedMessage, open func(context.Context) error) (refused string) {
	if f.dialogOpen {
		return reasonBusy
	}
	f.dialogOpen = true
	go func() {
		err := open(f.actions)
		f.do(func() {
			f.dialogOpen = false
			f.answer(p, command, err)
		})
	}()
	return ""
}

// worker does jobs that can wait for a disk, the system or the browser, one
// after the other.
type worker struct {
	ctx     context.Context // of all jobs
	jobs    []job
	working bool
}

type job struct {
	limit time.Duration // 0 for a job that limits itself
	// page is set for a job that reads what this page keeps. It is left out when
	// the page is not the active one any more.
	page *page
	run  func(ctx context.Context) error
	done func(err error) // called in the loop
}

// act gives the worker an action of the system for a command.
func (f *feed) act(p *page, command feedMessage, run func(context.Context) error) {
	f.enqueue(&f.system, job{limit: f.jobLimit, run: run, done: func(err error) { f.answer(p, command, err) }})
}

// save changes the configuration. A change that cannot be written stays in
// memory, so it is no failure of a command.
func (f *feed) save(change func(*config.Config)) {
	f.store(func() error { return f.cfg.store.Update(change) })
}

func (f *feed) store(run func() error) {
	f.enqueue(&f.saves, job{
		limit: f.jobLimit,
		run:   func(context.Context) error { return run() },
		done: func(err error) {
			if err != nil {
				f.warn("configuration not saved", "err", text.ErrorDetail(err))
			}
		},
	})
}

func (f *feed) enqueue(w *worker, j job) {
	w.jobs = append(w.jobs, j)
	if !w.working {
		f.nextJob(w)
	}
}

func (f *feed) nextJob(w *worker) {
	for len(w.jobs) > 0 && w.jobs[0].page != nil && w.jobs[0].page != f.page {
		w.jobs = w.jobs[1:]
	}
	w.working = len(w.jobs) > 0
	if !w.working {
		return
	}
	j := w.jobs[0]
	w.jobs = w.jobs[1:]
	go func() {
		err := j.do(w.ctx)
		f.do(func() {
			j.done(err)
			f.nextJob(w)
		})
	}()
}

func (j job) do(ctx context.Context) error {
	if j.limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, j.limit)
		defer cancel()
	}
	return runUntil(ctx, j.run)
}

// runUntil returns the error of run, or that of ctx when it ends first. It then
// leaves run behind.
func runUntil(ctx context.Context, run func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	result := make(chan error, 1)
	go func() { result <- run(ctx) }()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
