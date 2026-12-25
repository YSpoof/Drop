package tui

import (
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"drop/internal/text"
)

// offersList is the list of the offers that are not downloaded: the received
// files whose state is available.
type offersList struct {
	session Session
	status  *statusLine
	focused bool

	// known holds every file the peer offers, and files those of them that are
	// shown here. The others are in the downloads list.
	known    map[string]Item
	files    itemSet
	selected map[string]bool
	tree     treeView
	search   *search // nil while closed
}

// search is the open search of the offers below the level of the tree.
type search struct {
	query string
	// all are the files below the level by their relative paths, sorted, and
	// found those that match the query.
	all, found []Row
	lower      []string // the names of all in lower case
	scroll
}

func newOffersList(session Session, status *statusLine) *offersList {
	return &offersList{
		session:  session,
		status:   status,
		known:    map[string]Item{},
		files:    newItemSet(),
		selected: map[string]bool{},
	}
}

// searching reports whether the search is open. Then every key belongs to it.
func (o *offersList) searching() bool { return o.search != nil }

// keys are the key hints of the list or of its search.
func (o *offersList) keys() string {
	if o.searching() {
		return text.SearchKeys
	}
	return text.OffersKeys
}

func (o *offersList) init() tea.Cmd { return nil }

func (o *offersList) update(msg tea.Msg) (transition, tea.Cmd) {
	switch msg := msg.(type) {
	case events:
		o.apply(msg)
	case tea.KeyPressMsg:
		if o.searching() {
			o.searchKey(msg)
		} else {
			o.key(msg.String())
		}
	case tea.PasteMsg:
		if o.searching() {
			o.query(o.search.query + text.Clean(msg.Content))
		}
	}
	return nil, nil
}

func (o *offersList) apply(batch events) {
	changed := false
	for _, e := range batch {
		switch e := e.(type) {
		case OfferReceivedEvent:
			if e.Kind == KindFile {
				o.offered(e)
				changed = true
			}
		case OfferRemovedEvent:
			changed = o.hide(e.ID) || changed
			delete(o.known, e.ID)
		case ReceivedStateEvent:
			item, known := o.known[e.ID]
			switch {
			case !known:
			case e.State != ReceivedAvailable:
				changed = o.hide(e.ID) || changed
			case !o.files.has(e.ID):
				o.files.put(item)
				changed = true
			}
		}
	}
	if changed {
		o.refresh()
	}
}

// offered adds an offer. One that takes over a download, or that is one
// already, stays in the downloads list.
func (o *offersList) offered(e OfferReceivedEvent) {
	download := func(id string) bool {
		_, known := o.known[id]
		return known && !o.files.has(id)
	}
	taken := download(e.ID) || download(e.Replaces)
	o.hide(e.Replaces)
	delete(o.known, e.Replaces)
	item := Item{ID: e.ID, Path: e.Name, Size: e.Size}
	o.known[e.ID] = item
	if !taken {
		o.files.put(item)
	}
}

// hide takes an offer out of the list and reports whether it was there.
func (o *offersList) hide(id string) bool {
	if !o.files.has(id) {
		return false
	}
	o.files.remove(id)
	delete(o.selected, id)
	return true
}

// refresh reads the rows again after the offers changed.
func (o *offersList) refresh() {
	o.tree.rebuild(o.files.all())
	o.count()
	if o.searching() {
		o.load()
	}
}

func (o *offersList) count() {
	o.tree.count(func(id string) bool { return o.selected[id] })
}

func (o *offersList) key(key string) {
	switch key {
	case "space":
		if row, ok := o.tree.current(); ok {
			o.toggle(ids(row))
		}
	case "a":
		var all []string
		for _, row := range o.tree.rows {
			all = append(all, ids(row)...)
		}
		o.toggle(all)
	case "d":
		o.act(o.session.Pull)
	case "r":
		o.act(o.session.Dismiss)
	case "f":
		o.search = &search{}
		o.load()
	default:
		if o.tree.navigate(key, o.files.all()) {
			o.count()
		}
	}
}

// ids are the offers that a row stands for. ".." stands for none.
func ids(row Row) []string {
	switch row.Kind {
	case RowFile:
		return []string{row.ID}
	case RowFolder:
		return row.Items
	default:
		return nil
	}
}

// toggle selects the offers, or clears them when all of them are selected.
func (o *offersList) toggle(offers []string) {
	clearAll := !slices.ContainsFunc(offers, func(id string) bool { return !o.selected[id] })
	for _, id := range offers {
		if clearAll {
			delete(o.selected, id)
		} else {
			o.selected[id] = true
		}
	}
	o.count()
}

// act calls do with the selected offers, or with those of the row under the
// cursor when nothing is selected.
func (o *offersList) act(do func(...string)) {
	var targets []string
	if len(o.selected) > 0 {
		for _, item := range o.files.all() {
			if o.selected[item.ID] {
				targets = append(targets, item.ID)
			}
		}
	} else if row, ok := o.tree.current(); ok {
		targets = ids(row)
	}
	if len(targets) == 0 {
		*o.status = statusLine{text: text.NothingSelected}
		return
	}
	do(targets...)
}

// load reads the files that the search looks through.
func (o *offersList) load() {
	s := o.search
	prefix := ""
	if o.tree.level != "" {
		prefix = o.tree.level + "/"
	}
	s.all = s.all[:0]
	for _, item := range o.files.all() {
		if name, below := strings.CutPrefix(item.Path, prefix); below {
			s.all = append(s.all, Row{Kind: RowFile, Name: name, Path: item.Path, ID: item.ID, Size: item.Size})
		}
	}
	slices.SortStableFunc(s.all, compareNames)
	s.lower = s.lower[:0]
	for _, row := range s.all {
		s.lower = append(s.lower, strings.ToLower(row.Name))
	}
	o.filter()
}

// query changes the query and puts the cursor on the first result.
func (o *offersList) query(query string) {
	o.search.query, o.search.found, o.search.scroll = query, nil, scroll{}
	o.filter()
}

// filter reads the results. The cursor stays on its file when that is one.
func (o *offersList) filter() {
	s := o.search
	current := ""
	if s.cursor < len(s.found) {
		current = s.found[s.cursor].ID
	}
	query := strings.ToLower(s.query)
	s.found = s.found[:0]
	for i, row := range s.all {
		if strings.Contains(s.lower[i], query) {
			if row.ID == current {
				s.cursor = len(s.found)
			}
			s.found = append(s.found, row)
		}
	}
	s.clamp(len(s.found))
}

func (o *offersList) searchKey(msg tea.KeyPressMsg) {
	s := o.search
	switch msg.String() {
	case "esc":
		o.search = nil
	case "enter":
		if s.cursor < len(s.found) {
			row := s.found[s.cursor]
			o.tree.level, o.tree.rows, o.tree.scroll = LevelOf(row.Path), nil, scroll{}
			o.tree.rebuild(o.files.all())
			o.tree.cursorOn(RowFile, row.Path, row.ID)
			o.count()
		}
		o.search = nil
	case "backspace":
		if s.query != "" {
			_, size := utf8.DecodeLastRuneInString(s.query)
			o.query(s.query[:len(s.query)-size])
		}
	case "up", "down":
		s.key(msg.String(), len(s.found))
	default:
		if msg.Text != "" && msg.Mod&(tea.ModCtrl|tea.ModAlt) == 0 {
			o.query(s.query + msg.Text)
		}
	}
}

// mark shows how many of the offers of a row are selected.
func mark(selected, of int) string {
	switch selected {
	case 0:
		return "[ ] "
	case of:
		return "[x] "
	default:
		return "[-] "
	}
}

// offerRow renders a mark, a name and a size.
func offerRow(mark, name string, isPath bool, size int64, width int) string {
	return mark + columns(name, isPath, []detail{{text.Size(size), rankState}}, max(width-len(mark), 0))
}

func (o *offersList) view(width, height int) string {
	heading := text.ListOffers
	if o.tree.level != "" {
		heading += " · " + o.tree.level
	}
	list := listFrame{
		heading: heading,
		empty:   text.EmptyOffers,
		rows:    len(o.tree.rows),
		scroll:  &o.tree.scroll,
		focused: o.focused,
		row: func(i, width int) string {
			switch row := o.tree.rows[i]; row.Kind {
			case RowUp:
				return "    " + row.Name
			case RowFolder:
				return offerRow(mark(o.tree.tally[i], len(row.Items)), row.Name+"/", false, row.Size, width)
			default:
				return offerRow(mark(o.tree.tally[i], 1), row.Name, false, row.Size, width)
			}
		},
	}
	if s := o.search; s != nil {
		list.heading = heading + " · " + text.SearchPrompt(s.query)
		list.empty, list.rows, list.scroll = text.NoResults, len(s.found), &s.scroll
		list.row = func(i, width int) string {
			row := s.found[i]
			selected := 0
			if o.selected[row.ID] {
				selected = 1
			}
			return offerRow(mark(selected, 1), row.Name, true, row.Size, width)
		}
	}
	return list.render(width, height)
}
