package tui

import (
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"drop/internal/text"
)

// sentList is the list of everything this device offers.
type sentList struct {
	session Session
	status  *statusLine
	focused bool
	now     func() time.Time

	files itemSet
	sent  map[string]*sentFile
	// folders are the added folders. Each keeps its row while it is watched,
	// also when no file is left in it.
	folders []sentFolder
	// tree counts the delivered files of its folders.
	tree  treeView
	timer stallTimer
}

// sentFile is what a row of an own file shows besides its name and size.
type sentFile struct {
	addedID       string
	state, reason string
	bytes         int64
	meter         meter
}

// sentFolder is an added folder.
type sentFolder struct{ addedID, name string }

func newSentList(session Session, status *statusLine) *sentList {
	return &sentList{
		session: session,
		status:  status,
		now:     time.Now,
		files:   newItemSet(),
		sent:    map[string]*sentFile{},
	}
}

// keys are the key hints of the list.
func (s *sentList) keys() string { return text.SentKeys }

func (s *sentList) init() tea.Cmd { return nil }

func (s *sentList) update(msg tea.Msg) (transition, tea.Cmd) {
	switch msg := msg.(type) {
	case events:
		return nil, s.apply(msg)
	case stalledMsg:
		return nil, s.timer.expired(msg, s.now())
	case tea.KeyPressMsg:
		s.press(msg.String())
	}
	return nil, nil
}

func (s *sentList) press(key string) {
	switch key {
	case "x", "r":
		s.remove()
	default:
		if s.tree.navigate(key, s.files.all()) {
			s.count()
		}
	}
}

// addFolder offers a folder.
func (s *sentList) addFolder(path string) {
	name := path
	if absolute, err := filepath.Abs(path); err == nil {
		name = absolute
	}
	s.folders = append(s.folders, sentFolder{s.session.AddFolder(path), text.Clean(filepath.Base(name))})
	s.rebuild()
}

// rebuild reads the rows again after files or folders were added or removed.
func (s *sentList) rebuild() {
	s.tree.folders = nil
	for _, folder := range s.folders {
		s.tree.folders = append(s.tree.folders, folder.name)
	}
	s.tree.rebuild(s.files.all())
	s.count()
}

// remove takes back the row under the cursor. A folder of the top level is one
// that was added, or several of the same name: they are removed by their
// AddedID, which also ends the watching.
func (s *sentList) remove() {
	row, _ := s.tree.current()
	targets := ids(row)
	if row.Kind == RowFolder && s.tree.level == "" {
		targets = nil
		for _, id := range row.Items {
			if added := s.sent[id].addedID; !slices.Contains(targets, added) {
				targets = append(targets, added)
			}
		}
		s.folders = slices.DeleteFunc(s.folders, func(folder sentFolder) bool {
			if folder.name != row.Name {
				return false
			}
			if !slices.Contains(targets, folder.addedID) {
				targets = append(targets, folder.addedID)
			}
			return true
		})
	}
	if len(targets) == 0 {
		*s.status = statusLine{text: text.NothingSelected}
		return
	}
	s.session.Remove(targets...)
	s.rebuild()
}

func (s *sentList) apply(batch events) tea.Cmd {
	var cmd tea.Cmd
	added, changed := false, false
	for _, e := range batch {
		switch e := e.(type) {
		case OwnItemEvent:
			if e.Kind == KindFile {
				s.files.put(Item{ID: e.ID, Path: e.Name, Size: e.Size})
				s.sent[e.ID] = &sentFile{addedID: e.AddedID, state: OwnOffered}
				added = true
			}
		case OwnItemRemovedEvent:
			s.files.remove(e.ID)
			delete(s.sent, e.ID)
			added = true
		case AddedProblemEvent:
			if e.Reason == "duplicate" { // The first addition keeps its row.
				s.folders = slices.DeleteFunc(s.folders, func(folder sentFolder) bool { return folder.addedID == e.AddedID })
				added = true
			}
		case OwnStateEvent:
			if file := s.sent[e.ID]; file != nil {
				if !sending(e.State) {
					file.bytes, file.meter = 0, meter{}
				}
				file.state, file.reason = e.State, e.Reason
				changed = true
			}
		case ProgressEvent:
			if file := s.sent[e.ID]; file != nil && e.Own {
				file.bytes = e.Bytes
				now := s.now()
				file.meter.add(e.Bytes, now)
				if wait := s.timer.watch(&file.meter, now); wait != nil {
					cmd = wait
				}
			}
		}
	}
	switch {
	case added:
		s.rebuild()
	case changed:
		s.count()
	}
	return cmd
}

// sending reports whether a file of this state is being transferred.
func sending(state string) bool { return state == OwnSending || state == OwnSent }

func (s *sentList) count() {
	s.tree.count(func(id string) bool { return s.sent[id].state == OwnDelivered })
}

func (s *sentList) view(width, height int) string {
	heading := text.ListSent
	if s.tree.level != "" {
		heading += " · " + s.tree.level
	}
	return listFrame{
		heading: heading,
		empty:   text.EmptySent,
		rows:    len(s.tree.rows),
		scroll:  &s.tree.scroll,
		focused: s.focused,
		row:     s.row,
	}.render(width, height)
}

func (s *sentList) row(i, width int) string {
	row := s.tree.rows[i]
	switch row.Kind {
	case RowUp:
		return row.Name
	case RowFolder:
		return columns(strings.TrimSuffix(row.Name, "/")+"/", false, []detail{
			{text.FolderCount(s.tree.tally[i], len(row.Items)), rankState},
			{text.Size(row.Size), rankBytes},
		}, width)
	}
	file := s.sent[row.ID]
	state := text.SentState(file.state)
	switch {
	case sending(file.state):
		return columns(row.Name, false, progressDetails(state, file.bytes, row.Size, file.meter.rate(s.now())), width)
	case file.state == OwnFailed:
		state = text.Failed(text.FailReason(file.reason))
	}
	return columns(row.Name, false, []detail{{state, rankState}, {text.Size(row.Size), rankBytes}}, width)
}
