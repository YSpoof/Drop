package tui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"drop/internal/clipboard"
	"drop/internal/config"
	"drop/internal/text"
)

// This file is the root of the interactive interface. It alone decides which
// screen is shown, starts and ends sessions, and ends the program.
//
// What a screen can rely on, so that filling one never needs a change here:
//
//   - It implements screen. The root shows it with a tea.WindowSizeMsg, when the
//     size is known, and then init.
//   - It leaves by returning a transition from update: toMenu, toCode,
//     toSettings, startHost, startJoin(code) or quit. Nil stays. toMenu also
//     ends the session, and asks first while transfers run or wait, so a screen
//     returns it without a check.
//   - It gets key presses and pastes only while it is shown and not covered. It
//     never gets Ctrl+C, which the root handles everywhere.
//   - It gets the events of the session as one message of type events for each
//     batch. The transfer screen exists from the start of a session and gets
//     every message except keys and pastes also while another screen is shown.
//   - It gets the copiedMsg of a copy only while it is still shown.
//   - It shares services: the configuration, the server, copy, the texts for
//     the end of a session, and the update notice.
//   - The transfer screen and its lists call Session directly, except Host,
//     Join and End, which belong to the root.
//   - It never prints, and never returns tea.Quit.

// endLimit is how long the end of a session waits to tell the peer.
const endLimit = 2 * time.Second

// Deps are what the interactive interface needs from the program.
type Deps struct {
	Config *config.Store
	Server config.Server
	// Copy puts text on the clipboard.
	Copy func(ctx context.Context, text string) error
	// NewSession creates the engine of each session.
	NewSession NewSession
	// ProtocolVersion is the peer protocol version of this client.
	ProtocolVersion int
	Start           Start
	// Input and Output are the terminal. Nil means stdin and stdout.
	Input  io.Reader
	Output io.Writer
}

// Start holds the command-line arguments of the interactive mode. With neither
// Host nor Code the menu opens.
type Start struct {
	Host bool
	// Code is the code to join, or "".
	Code string
	// DownloadDir replaces the download folder for this run, or is "".
	DownloadDir string
	// Files and Folders are offered in the first session that connects.
	Files, Folders []string
}

// Run shows the screens until the user leaves. It returns after the terminal
// was restored and the session ended. The message of an error is a sentence for
// the user. The end of ctx and an interrupt count as leaving.
func Run(ctx context.Context, deps Deps) error {
	return newApp(deps).run(ctx)
}

func (a *app) run(ctx context.Context) error {
	options := []tea.ProgramOption{tea.WithContext(ctx)}
	if a.deps.Input != nil {
		options = append(options, tea.WithInput(a.deps.Input))
	}
	if a.deps.Output != nil {
		options = append(options, tea.WithOutput(a.deps.Output))
	}
	_, err := tea.NewProgram(a, options...).Run()
	a.close()
	switch {
	case a.err != nil:
		return a.err
	case a.failure() != nil:
		return a.failure()
	case err == nil, errors.Is(err, tea.ErrInterrupted), ctx.Err() != nil:
		return nil
	default:
		return errors.New(text.ErrInternal(err.Error()))
	}
}

// screen is one screen, or a part of one that handles messages.
type screen interface {
	// init returns the first command of the screen, such as a blinking cursor.
	init() tea.Cmd
	// update handles a message. A transition other than nil leaves the screen.
	update(msg tea.Msg) (transition, tea.Cmd)
	// view renders the screen into at most width columns and height rows. Every
	// size from 1x1 on can occur.
	view(width, height int) string
}

// events is the message with one batch of events of the current session.
type events []Event

// transition is what a screen asks of the root.
type transition func(*app) tea.Cmd

// toMenu ends the session, when there is one, and shows the menu. It asks for
// confirmation when transfers would stop.
func toMenu(a *app) tea.Cmd {
	if a.session != nil && len(a.session.active) > 0 {
		a.confirm = keyLeave
		return nil
	}
	return a.openMenu("")
}

// toCode shows the empty code entry.
func toCode(a *app) tea.Cmd {
	return a.show(newCodeScreen(a.services, "", "", false))
}

// toSettings shows the settings.
func toSettings(a *app) tea.Cmd {
	return a.show(newSettingsScreen(a.services))
}

// startHost starts a session with a new code.
func startHost(a *app) tea.Cmd { return a.start("") }

// startJoin starts a session with the code of another device.
func startJoin(code string) transition {
	return func(a *app) tea.Cmd { return a.start(code) }
}

// quit ends the program. It is the only source of tea.Quit. The session ends
// after the terminal was restored, see close.
func quit(*app) tea.Cmd { return tea.Quit }

// services are shared by all screens.
type services struct {
	config *config.Store
	server config.Server
	// downloadLink is where the newest client for this computer is.
	downloadLink string
	// updateNotice says that a newer client exists, or is "".
	updateNotice    string
	protocolVersion int
	clipboard       func(ctx context.Context, text string) error
	// shown counts the screens shown so far, so it names the current one.
	shown int
}

// copiedMsg is the result of services.copy.
type copiedMsg struct {
	// screen is the value of services.shown when the copy was asked for.
	screen int
	// status is the sentence to show.
	status string
	failed bool
}

// copy puts content on the clipboard. The screen then gets a copiedMsg with
// done, or with the result of failed for the detail of the error. It is called
// in update, so that the result belongs to the current screen.
func (s *services) copy(content, done string, failed func(detail string) string) tea.Cmd {
	asked := s.shown
	return func() tea.Msg {
		err := s.clipboard(context.Background(), content)
		switch {
		case err == nil:
			return copiedMsg{screen: asked, status: done}
		case errors.Is(err, clipboard.ErrNoTool):
			return copiedMsg{screen: asked, status: text.NoClipboard, failed: true}
		default:
			return copiedMsg{screen: asked, status: failed(text.Clean(err.Error())), failed: true}
		}
	}
}

// outcomeText is the sentence for the end of a session.
func (s *services) outcomeText(e SessionEndedEvent) string {
	return OutcomeText(e, s.protocolVersion, s.downloadLink)
}

// waitingText is the sentence for the return of a host to waiting.
func (s *services) waitingText(e LinkStateEvent) string {
	return WaitingText(e, s.protocolVersion, s.downloadLink)
}

// session is the current session as the root sees it.
type session struct {
	number   int
	engine   Session
	queue    *Queue
	transfer *transferScreen
	// code is the code this device joined, or "" on a host.
	code string
	// connected is set once a link was open.
	connected bool
	// active holds the transfers that run or wait to start, in both directions.
	active map[itemKey]bool
	// left is closed when the root leaves the session.
	left chan struct{}
}

// batchMsg carries the events of the session with this number.
type batchMsg struct {
	session int
	events  events
}

// wait returns a command that waits for the next events.
func (s *session) wait() tea.Cmd {
	return func() tea.Msg {
		select {
		case <-s.queue.Ready():
			return batchMsg{s.number, s.queue.Take()}
		case <-s.left:
			return nil
		}
	}
}

// track keeps active up to date.
func (s *session) track(e Event) {
	switch e := e.(type) {
	case OwnStateEvent:
		s.setActive(itemKey{true, e.ID}, e.State == OwnQueued || e.State == OwnSending || e.State == OwnSent)
	case OwnItemRemovedEvent:
		s.setActive(itemKey{true, e.ID}, false)
	case ReceivedStateEvent:
		s.setActive(itemKey{false, e.ID},
			e.State == ReceivedPulled || e.State == ReceivedReceiving || e.State == ReceivedInterrupted)
	case OfferReceivedEvent:
		s.setActive(itemKey{false, e.Replaces}, false)
	case OfferRemovedEvent:
		s.setActive(itemKey{false, e.ID}, false)
	case SessionEndedEvent:
		clear(s.active)
	}
}

func (s *session) setActive(item itemKey, active bool) {
	if active {
		s.active[item] = true
	} else {
		delete(s.active, item)
	}
}

// app is the root model.
type app struct {
	deps     Deps
	services *services
	size     tea.WindowSizeMsg // zero until the terminal reported it
	screen   screen
	session  *session     // nil without a session
	confirm  confirmation // covers screen unless it is "", only with a session
	started  int          // sessions started so far
	ending   sync.WaitGroup
	// files and folders are the command-line paths no session has offered yet.
	files, folders []string
	// notice waits for the menu while the donation reminder is shown.
	notice string
	err    error // why the program ends, nil when the user leaves
	// failed ends with the first failure in the background as its cause, or
	// without one when the program is over. fail ends it, from any goroutine.
	failed context.Context
	fail   context.CancelCauseFunc
}

func newApp(deps Deps) *app {
	failed, fail := context.WithCancelCause(context.Background())
	return &app{
		deps:   deps,
		failed: failed,
		fail:   fail,
		services: &services{
			config:          deps.Config,
			server:          deps.Server,
			downloadLink:    deps.Server.DownloadLink(runtime.GOOS),
			protocolVersion: deps.ProtocolVersion,
			clipboard:       deps.Copy,
		},
		files:   deps.Start.Files,
		folders: deps.Start.Folders,
	}
}

// Init shows the first screen and waits for failures in the background.
func (a *app) Init() tea.Cmd {
	if a.deps.Start.Host || a.deps.Start.Code != "" {
		return tea.Batch(a.waitFailure, a.start(a.deps.Start.Code))
	}
	return tea.Batch(a.waitFailure, a.openMenu(""))
}

// failureMsg is the reason of a failure in the background.
type failureMsg struct{ err error }

// waitFailure is the command that waits for a failure in the background.
func (a *app) waitFailure() tea.Msg {
	<-a.failed.Done()
	if err := a.failure(); err != nil {
		return failureMsg{err}
	}
	return nil
}

// failure returns the first failure in the background, or nil.
func (a *app) failure() error {
	if err := context.Cause(a.failed); err != context.Canceled {
		return err
	}
	return nil
}

// failInternal reports an internal failure from any goroutine. It ends the
// program, after which main prints it.
func (a *app) failInternal(detail string) {
	a.fail(errors.New(text.ErrInternal(text.Clean(detail))))
}

// Update routes a message.
func (a *app) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	return a, a.route(msg)
}

func (a *app) route(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return a.key(msg)
	case tea.PasteMsg:
		if a.confirm != "" {
			return nil
		}
		return a.toScreen(msg)
	case batchMsg:
		return a.receive(msg)
	case failureMsg:
		a.err = msg.err
		return quit(a)
	case copiedMsg:
		if msg.screen != a.services.shown {
			return nil
		}
		return a.toScreen(msg)
	case tea.WindowSizeMsg:
		a.size = msg
	}
	return a.forward(msg)
}

// key handles a key press: the confirmation comes first, then Ctrl+C, then the
// current screen.
func (a *app) key(msg tea.KeyPressMsg) tea.Cmd {
	if a.confirm != "" {
		switch a.confirm.answer(msg.String()) {
		case answerExit:
			return quit(a)
		case answerLeave:
			return a.openMenu("")
		case answerContinue:
			a.confirm = ""
		}
		return nil
	}
	if msg.String() != keyExit {
		return a.toScreen(msg)
	}
	if a.session == nil {
		return quit(a)
	}
	a.confirm = keyExit
	return nil
}

// toScreen gives a message to the current screen and makes its transition.
func (a *app) toScreen(msg tea.Msg) tea.Cmd {
	next, cmd := a.screen.update(msg)
	if next == nil {
		return cmd
	}
	return tea.Batch(cmd, next(a))
}

// forward gives a message to the current screen, and to the transfer screen
// when that is not shown yet.
func (a *app) forward(msg tea.Msg) tea.Cmd {
	var behind tea.Cmd
	if a.session != nil && a.screen != screen(a.session.transfer) {
		_, behind = a.session.transfer.update(msg)
	}
	return tea.Batch(behind, a.toScreen(msg))
}

// receive applies a batch of events, unless its session was left.
func (a *app) receive(batch batchMsg) tea.Cmd {
	s := a.session
	if s == nil || s.number != batch.session {
		return nil
	}
	cmds := []tea.Cmd{s.wait()}
	for _, e := range batch.events {
		s.track(e)
		cmds = append(cmds, a.apply(e))
		if a.session != s {
			return tea.Batch(cmds...)
		}
	}
	return tea.Batch(append(cmds, a.forward(batch.events))...)
}

// apply does what the root has to do for an event of the current session.
func (a *app) apply(e Event) tea.Cmd {
	switch e := e.(type) {
	case ServerEvent:
		if e.Connected && config.UpdateAvailable(e.ClientVersion) {
			a.services.updateNotice = text.UpdateAvailable(a.services.downloadLink)
		}
	case LinkStateEvent:
		if e.State == LinkConnected && !a.session.connected {
			a.session.connected = true
			a.files, a.folders = nil, nil
			return a.show(a.session.transfer)
		}
	case SessionEndedEvent:
		return a.sessionEnded(e)
	}
	return nil
}

// sessionEnded shows where a session that ended by itself leads. The transfer
// screen stays open when its content can still be of use.
func (a *app) sessionEnded(e SessionEndedEvent) tea.Cmd {
	reason := a.services.outcomeText(e)
	connected, code := a.session.connected, a.session.code
	if e.Outcome == OutcomeLost && !connected {
		reason = text.CodeLapsed
	}
	switch e.Outcome {
	case OutcomeServerUnsupported:
		a.err = errors.New(reason)
		return quit(a)
	case OutcomeJoinFailed, OutcomeUnreachable:
		if code != "" {
			a.endSession()
			return a.show(newCodeScreen(a.services, code, reason, false))
		}
	case OutcomeEnded, OutcomeLost, OutcomeReplaced:
		if connected {
			return nil
		}
	}
	return a.openMenu(reason)
}

// start starts a session that joins code, or hosts when code is empty.
func (a *app) start(code string) tea.Cmd {
	a.endSession()
	dir, err := a.deps.Config.DownloadDir(a.deps.Start.DownloadDir)
	if err != nil {
		return a.openMenu(text.ErrorLine(text.ErrNoDownloadDir))
	}
	if err := config.PrepareDownloadDir(dir); err != nil {
		return a.openMenu(text.ErrorLine(text.Clean(text.ErrDownloadDir(dir, text.ErrorDetail(err)))))
	}
	queue := NewQueue()
	engine := a.deps.NewSession(dir, func(e Event) {
		// The queue of a session that was left is no longer read.
		if failure, ok := e.(FailureEvent); ok {
			a.failInternal(failure.Detail)
			return
		}
		queue.Push(e)
	})
	a.started++
	s := &session{
		number:   a.started,
		engine:   engine,
		queue:    queue,
		transfer: newTransferScreen(a.services, engine, code == ""),
		code:     code,
		active:   map[itemKey]bool{},
		left:     make(chan struct{}),
	}
	a.session = s
	for _, path := range a.files {
		engine.AddFile(path)
	}
	for _, path := range a.folders {
		s.transfer.sent.addFolder(path)
	}
	if code == "" {
		engine.Host()
		return tea.Batch(s.wait(), a.show(newWaitingScreen(a.services)))
	}
	engine.Join(code)
	return tea.Batch(s.wait(), a.show(newCodeScreen(a.services, code, "", true)))
}

// endSession leaves the current session. The peer is told in the background,
// so the screens stay responsive; close waits for it.
func (a *app) endSession() {
	s := a.session
	if s == nil {
		return
	}
	a.session, a.confirm = nil, ""
	close(s.left)
	a.ending.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), endLimit)
		defer cancel()
		// Bubble Tea recovers only in its own goroutines.
		defer func() {
			if r := recover(); r != nil {
				a.failInternal(fmt.Sprint(r))
			}
		}()
		s.engine.End(ctx)
	})
}

// close ends the session that is still open, however the program ended, and
// waits until every session has ended.
func (a *app) close() {
	a.endSession()
	a.ending.Wait()
	a.fail(nil)
}

// openMenu ends the session and shows the menu with a notice, which can be
// empty. A due donation reminder comes first; it leads to the menu once it was
// closed.
func (a *app) openMenu(notice string) tea.Cmd {
	a.endSession()
	a.notice = cmp.Or(notice, a.notice)
	if a.deps.Config.Config().CLI.ReminderDue() {
		return a.show(newDonationScreen(a.services))
	}
	notice, a.notice = a.notice, ""
	return a.show(newMenuScreen(a.services, len(a.files)+len(a.folders), notice))
}

// show makes s the current screen.
func (a *app) show(s screen) tea.Cmd {
	a.screen = s
	a.services.shown++
	if a.size == (tea.WindowSizeMsg{}) {
		return s.init()
	}
	_, resized := s.update(a.size)
	return tea.Batch(resized, s.init())
}

// View renders the current screen, always on the alternate screen.
func (a *app) View() tea.View {
	v := tea.NewView("")
	v.AltScreen = true
	width, height := a.size.Width, a.size.Height
	switch {
	case width <= 0 || height <= 0: // not known yet
	case a.confirm != "":
		v.SetContent(a.confirm.view(width, height, len(a.session.active)))
	default:
		v.SetContent(a.screen.view(width, height))
	}
	return v
}
