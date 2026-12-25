package tui

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"drop/internal/text"
)

// downloadsList is the list of the received texts, and of the received files
// that were pulled, whatever became of them.
type downloadsList struct {
	session Session
	status  *statusLine
	focused bool
	now     func() time.Time

	// all holds every received item. The rows are those that are not offers:
	// the running ones, then the waiting ones in the order of their requests,
	// then the ended ones, the newest first.
	all  map[string]*download
	rows []*download
	scroll
	// entered counts the requests and ends, which order the rows.
	entered int
	timer   stallTimer
}

// download is a received item.
type download struct {
	id, name string
	size     int64
	// bytes are those held, of this or of an earlier transfer.
	bytes                  int64
	state, reason, savedAs string
	// gone is set when the peer no longer offers a download that did not end
	// well.
	gone   bool
	isText bool
	// content is a text as the peer sent it, and firstLine what its row shows.
	content, firstLine string
	order              int
	meter              meter
}

func newDownloadsList(session Session, status *statusLine) *downloadsList {
	return &downloadsList{session: session, status: status, now: time.Now, all: map[string]*download{}}
}

// textAtCursor returns the received text under the cursor as the peer sent it.
func (d *downloadsList) textAtCursor() (content string, ok bool) {
	if item := d.current(); item != nil && item.isText {
		return item.content, true
	}
	return "", false
}

// keys are the key hints of the list.
func (d *downloadsList) keys() string { return text.DownloadsKeys }

func (d *downloadsList) init() tea.Cmd { return nil }

func (d *downloadsList) current() *download {
	if d.cursor >= len(d.rows) {
		return nil
	}
	return d.rows[d.cursor]
}

func (d *downloadsList) update(msg tea.Msg) (transition, tea.Cmd) {
	switch msg := msg.(type) {
	case events:
		return nil, d.apply(msg)
	case stalledMsg:
		return nil, d.timer.expired(msg, d.now())
	case tea.KeyPressMsg:
		d.press(msg.String())
	}
	return nil, nil
}

func (d *downloadsList) press(key string) {
	item := d.current()
	switch {
	case key == "x" && item != nil && downloadRank(item.state) < endedRank:
		d.session.Stop(item.id)
	case key == "d" && item != nil && item.state == ReceivedFailed:
		if item.gone {
			*d.status = statusLine{text: text.DownloadFailed(item.name, text.NoLongerOffered), failed: true}
			return
		}
		d.session.Pull(item.id)
	default:
		d.key(key, len(d.rows))
	}
}

func (d *downloadsList) apply(batch events) tea.Cmd {
	var cmd tea.Cmd
	changed := false
	for _, e := range batch {
		switch e := e.(type) {
		case OfferReceivedEvent:
			changed = d.offered(e) || changed
		case OfferRemovedEvent:
			changed = d.removed(e.ID) || changed
		case ReceivedStateEvent:
			item := d.all[e.ID]
			switch {
			case item == nil:
				continue
			case e.State == ReceivedDismissed:
				delete(d.all, e.ID)
			default:
				d.setState(item, e.State, e.Reason)
				item.savedAs = e.SavedAs
				if e.State == ReceivedDone {
					item.bytes = item.size
				}
			}
			changed = true
		case ProgressEvent:
			if item := d.all[e.ID]; item != nil && !e.Own {
				item.bytes, item.size = e.Bytes, e.Size
				if item.state == ReceivedReceiving {
					now := d.now()
					item.meter.add(e.Bytes, now)
					if wait := d.timer.watch(&item.meter, now); wait != nil {
						cmd = wait
					}
				}
			}
		}
	}
	if changed {
		d.refresh()
	}
	return cmd
}

// offered takes a new offer and reports whether a row changed. An offer that
// takes over a download keeps its row.
func (d *downloadsList) offered(e OfferReceivedEvent) bool {
	old := cmp.Or(d.all[e.Replaces], d.all[e.ID])
	listed := old != nil && old.state != ReceivedAvailable
	item := old
	// A download the peer had given up is over: the offer is a new item.
	if !listed || old.gone {
		item = &download{state: ReceivedAvailable}
	}
	delete(d.all, e.Replaces)
	item.id, item.name, item.size, item.bytes = e.ID, e.Name, e.Size, e.Held
	d.all[e.ID] = item
	if e.Kind == KindText && !item.isText {
		item.isText, item.content = true, e.Text
		item.firstLine, _, _ = strings.Cut(strings.TrimSpace(text.CleanBlock(e.Text)), "\n")
		d.setState(item, ReceivedDone, "")
		*d.status = statusLine{text: text.ReceivedText}
	}
	return listed || item.state != ReceivedAvailable
}

// removed takes the withdrawal of an offer and reports whether a row changed.
func (d *downloadsList) removed(id string) bool {
	item := d.all[id]
	switch {
	case item == nil || item.state == ReceivedDone:
		return false
	case item.state == ReceivedAvailable:
		delete(d.all, id)
		return false
	}
	// A download that failed before keeps the reason it has.
	if item.state != ReceivedFailed {
		d.setState(item, ReceivedFailed, "")
	}
	item.gone = true
	return true
}

func (d *downloadsList) setState(item *download, state, reason string) {
	before := downloadRank(item.state)
	if item.state == ReceivedAvailable || (before == endedRank) != (downloadRank(state) == endedRank) {
		d.entered++
		item.order = d.entered
	}
	if state != ReceivedReceiving {
		item.meter = meter{}
	}
	item.state, item.reason = state, reason
}

// endedRank is the group of the downloads that neither run nor wait.
const endedRank = 2

// downloadRank is the group of a state in the order of the list.
func downloadRank(state string) int {
	switch state {
	case ReceivedReceiving:
		return 0
	case ReceivedPulled, ReceivedInterrupted:
		return 1
	default:
		return endedRank
	}
}

// refresh reads the rows again. A cursor on the first row stays at the top, any
// other stays on its download while that is listed.
func (d *downloadsList) refresh() {
	var current *download
	if d.cursor > 0 {
		current = d.current()
	}
	d.rows = slices.AppendSeq(d.rows[:0], maps.Values(d.all))
	d.rows = slices.DeleteFunc(d.rows, func(item *download) bool { return item.state == ReceivedAvailable })
	slices.SortFunc(d.rows, func(a, b *download) int {
		rank := downloadRank(a.state)
		byOrder := cmp.Compare(a.order, b.order)
		if rank == endedRank {
			byOrder = -byOrder
		}
		return cmp.Or(cmp.Compare(rank, downloadRank(b.state)), byOrder)
	})
	if i := slices.Index(d.rows, current); i >= 0 {
		d.cursor = i
	}
	d.clamp(len(d.rows))
}

func (d *downloadsList) view(width, height int) string {
	return listFrame{
		heading: text.ListDownloads,
		empty:   text.EmptyDownloads,
		rows:    len(d.rows),
		scroll:  &d.scroll,
		focused: d.focused,
		row:     d.row,
	}.render(width, height)
}

func (d *downloadsList) row(i, width int) string {
	item := d.rows[i]
	state := text.DownloadState(item.state)
	switch {
	case item.isText:
		return columns(text.TextItem(item.firstLine), false, nil, width)
	case item.state == ReceivedReceiving:
		return columns(item.name, true, progressDetails(state, item.bytes, item.size, item.meter.rate(d.now())), width)
	case item.state == ReceivedDone:
		return columns(cmp.Or(item.savedAs, item.name), true,
			[]detail{{state, rankState}, {text.Size(item.size), rankBytes}}, width)
	case item.state == ReceivedFailed:
		return columns(item.name, true, []detail{{failure(item.reason), rankState}}, width)
	}
	details := []detail{{state, rankState}}
	if item.state == ReceivedInterrupted || item.bytes > 0 {
		details = append(details, detail{text.Percent(item.bytes, item.size), rankPercent})
	}
	return columns(item.name, true, details, width)
}

// failure is the state of a failed download. Without a reason the peer no
// longer offers the file.
func failure(reason string) string {
	switch reason {
	case "":
		return text.Failed(text.NoLongerOffered)
	case "inUse":
		return text.FailReason(reason)
	default:
		return text.Failed(text.FailReason(reason))
	}
}
