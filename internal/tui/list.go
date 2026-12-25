package tui

import (
	"cmp"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"drop/internal/text"
)

// What the three lists of the transfer screen share: the cursor and the rows
// that fit, the folder tree, and the rows with the progress of a transfer.

// scroll is the cursor of a list and the first row that is shown.
type scroll struct{ cursor, top int }

// key moves the cursor through n rows.
func (s *scroll) key(key string, n int) {
	switch key {
	case "up":
		s.cursor--
	case "down":
		s.cursor++
	}
	s.clamp(n)
}

// clamp keeps the cursor on one of n rows.
func (s *scroll) clamp(n int) { s.cursor = max(min(s.cursor, n-1), 0) }

// window returns the range of n rows that height lines show, with the cursor in
// it.
func (s *scroll) window(n, height int) (from, to int) {
	s.top = max(min(s.top, s.cursor), s.cursor-height+1)
	s.top = max(min(s.top, n-height), 0)
	return s.top, min(s.top+height, n)
}

// listFrame is what renderList shows of a list.
type listFrame struct {
	heading string
	// empty is the line of a list without rows.
	empty   string
	rows    int
	scroll  *scroll
	focused bool
	// row renders one row in width columns.
	row func(i, width int) string
}

// cursorMark starts the row under the cursor of the focused list.
const cursorMark = "> "

// render returns the heading and the rows that fit below it.
func (l listFrame) render(width, height int) string {
	if width < 1 || height < 1 {
		return ""
	}
	var lines []string
	from, to := l.scroll.window(l.rows, height-1)
	position := ""
	if to > from && to-from < l.rows {
		position = "  " + text.ScrollPosition(from+1, to, l.rows)
	}
	heading := ansi.Truncate(l.heading, max(width-ansi.StringWidth(position), 0), "…")
	lines = append(lines, title(heading+position, width))
	if l.rows == 0 && height > 1 {
		lines = append(lines, ansi.Truncate(l.empty, width, "…"))
	}
	for i := from; i < to; i++ {
		current := l.focused && i == l.scroll.cursor
		mark := "  "
		if current {
			mark = cursorMark
		}
		line := ansi.Truncate(mark+l.row(i, max(width-len(mark), 0)), width, "…")
		if current {
			line = selectedStyle.Render(line)
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// The ranks of the details of a row. A narrow row loses the details of the
// highest rank first. Those up to rankState always stay, and the state is
// shortened.
const (
	rankPercent = iota
	rankState
	rankRemaining
	rankSpeed
	rankBytes
	rankBar
)

// The columns a name keeps before a detail is dropped, and before the state is
// shortened.
const (
	roomyName = 16
	shortName = 8
)

// detail is a part of the right side of a row.
type detail struct {
	text string
	rank int
}

// columns renders name at the left and the details at the right end of width
// columns. A path that is too long loses its start, and any other name its end.
func columns(name string, isPath bool, details []detail, width int) string {
	used := func() int {
		n := 0
		for _, d := range details {
			n += 2 + ansi.StringWidth(d.text)
		}
		return n
	}
	nameWidth := ansi.StringWidth(name)
	for min(nameWidth, roomyName)+used() > width {
		worst := -1
		for i, d := range details {
			if d.rank > rankState && (worst < 0 || d.rank > details[worst].rank) {
				worst = i
			}
		}
		if worst < 0 {
			break
		}
		details = slices.Delete(details, worst, worst+1)
	}
	if over := min(nameWidth, shortName) + used() - width; over > 0 {
		for i, d := range details {
			if d.rank == rankState {
				details[i].text = ansi.Truncate(d.text, max(ansi.StringWidth(d.text)-over, 1), "…")
			}
		}
	}
	room := max(width-used(), 0)
	switch {
	case nameWidth <= room:
	case isPath:
		name = ansi.TruncateLeft(name, nameWidth-room+1, "…")
	default:
		name = ansi.Truncate(name, room, "…")
	}
	if len(details) == 0 {
		return name
	}
	var right []string
	for _, d := range details {
		right = append(right, d.text)
	}
	end := strings.Join(right, "  ")
	return name + strings.Repeat(" ", max(width-ansi.StringWidth(name)-ansi.StringWidth(end), 1)) + end
}

const (
	// stallTime is how long a transfer can bring no byte before its speed is
	// unknown.
	stallTime = 5 * time.Second
	// sampleTime is the shortest time over which a speed is measured.
	sampleTime = 500 * time.Millisecond
	// smoothing is how slowly the speed follows a change.
	smoothing = 3 * time.Second
	barWidth  = 10
)

// meter measures the speed of one transfer from its progress. Its zero value is
// ready.
type meter struct {
	speed float64 // bytes per second, 0 while unknown
	// bytes were done at the time sampled.
	bytes   int64
	sampled time.Time
	// latest is the newest count of bytes, which last grew at moved.
	latest int64
	moved  time.Time
}

// add takes the bytes done at now.
func (m *meter) add(bytes int64, now time.Time) {
	if m.sampled.IsZero() || bytes < m.latest || now.Sub(m.moved) >= stallTime {
		*m = meter{bytes: bytes, sampled: now, latest: bytes, moved: now}
		return
	}
	if bytes > m.latest {
		m.latest, m.moved = bytes, now
	}
	passed := now.Sub(m.sampled)
	if passed < sampleTime {
		return
	}
	measured := float64(bytes-m.bytes) / passed.Seconds()
	if m.speed == 0 {
		m.speed = measured
	} else {
		m.speed += (measured - m.speed) * float64(passed) / float64(passed+smoothing)
	}
	m.bytes, m.sampled = bytes, now
}

// rate is the speed at now, or 0 when none is known.
func (m *meter) rate(now time.Time) float64 {
	if now.Sub(m.moved) >= stallTime {
		return 0
	}
	return m.speed
}

// stallTimer redraws the screen when a transfer stops to bring bytes, which no
// event reports. It runs only while a speed is shown.
type stallTimer struct {
	// meter is the one of the newest progress.
	meter   *meter
	pending bool
}

// stalledMsg is the end of the wait of a stallTimer.
type stalledMsg struct{ timer *stallTimer }

// watch returns the command that waits until the speed of m would be unknown.
func (t *stallTimer) watch(m *meter, now time.Time) tea.Cmd {
	t.meter = m
	if t.pending || m.rate(now) == 0 {
		return nil
	}
	t.pending = true
	return tea.Tick(m.moved.Add(stallTime).Sub(now), func(time.Time) tea.Msg { return stalledMsg{t} })
}

// expired handles the message of a timer, which may be another one.
func (t *stallTimer) expired(msg stalledMsg, now time.Time) tea.Cmd {
	if msg.timer != t {
		return nil
	}
	t.pending = false
	return t.watch(t.meter, now)
}

// progressDetails are the details of a running transfer. speed is 0 while
// unknown.
func progressDetails(state string, bytes, size int64, speed float64) []detail {
	filled := barWidth
	if bytes < size {
		filled = int(float64(max(bytes, 0)) / float64(size) * barWidth)
	}
	details := []detail{
		{state, rankState},
		{strings.Repeat("█", filled) + strings.Repeat("░", barWidth-filled), rankBar},
		{text.Percent(bytes, size), rankPercent},
		{text.SizeProgress(bytes, size), rankBytes},
	}
	if speed > 0 {
		seconds := min(float64(max(size-bytes, 0))/speed, 1e9)
		details = append(details,
			detail{text.Speed(speed), rankSpeed},
			detail{text.Remaining(time.Duration(seconds * float64(time.Second))), rankRemaining})
	}
	return details
}

// itemSet keeps the items of a folder tree in the order of their arrival.
type itemSet struct {
	items []Item // a removed one has no ID until all drops it
	index map[string]int
}

func newItemSet() itemSet { return itemSet{index: map[string]int{}} }

func (s *itemSet) has(id string) bool {
	_, ok := s.index[id]
	return ok
}

// put adds an item, or replaces the one with its ID.
func (s *itemSet) put(item Item) {
	if i, ok := s.index[item.ID]; ok {
		s.items[i] = item
		return
	}
	s.index[item.ID] = len(s.items)
	s.items = append(s.items, item)
}

func (s *itemSet) remove(id string) {
	if i, ok := s.index[id]; ok {
		s.items[i] = Item{}
		delete(s.index, id)
	}
}

// all returns the items.
func (s *itemSet) all() []Item {
	if len(s.items) != len(s.index) {
		s.items = slices.DeleteFunc(s.items, func(item Item) bool { return item.ID == "" })
		for i, item := range s.items {
			s.index[item.ID] = i
		}
	}
	return s.items
}

// treeView is one level of a folder tree with its cursor.
type treeView struct {
	level string
	rows  []Row
	// folders are the names of folders that the top shows also without items.
	folders []string
	// tally is, for each row, how many of its items passed the last count.
	tally []int
	scroll
}

// current returns the row under the cursor.
func (t *treeView) current() (Row, bool) {
	if t.cursor >= len(t.rows) {
		return Row{}, false
	}
	return t.rows[t.cursor], true
}

// rebuild reads the rows of the level, or of the closest one above that still
// has items. A cursor on the first row stays at the top, any other stays on its
// row when that is still there.
func (t *treeView) rebuild(items []Item) {
	row, had := t.current()
	had = had && t.cursor > 0
	level := NearestLevel(items, t.level)
	if level != t.level {
		t.level, t.cursor, had = level, 0, false
	}
	t.rows = Rows(items, t.level)
	if t.level == "" {
		for _, name := range t.folders {
			row := Row{Kind: RowFolder, Name: name, Path: name}
			i, found := slices.BinarySearchFunc(t.rows, row, func(a, b Row) int {
				return cmp.Or(cmp.Compare(a.Kind, b.Kind), compareNames(a, b))
			})
			if !found {
				t.rows = slices.Insert(t.rows, i, row)
			}
		}
	}
	if had {
		t.cursorOn(row.Kind, row.Path, row.ID)
	}
	t.clamp(len(t.rows))
}

// cursorOn moves the cursor to the row of a path, and of an ID for a file.
func (t *treeView) cursorOn(kind RowKind, path, id string) {
	i := slices.IndexFunc(t.rows, func(r Row) bool { return r.Kind == kind && r.Path == path && r.ID == id })
	if i >= 0 {
		t.cursor = i
	}
}

// count fills tally.
func (t *treeView) count(pass func(id string) bool) {
	t.tally = make([]int, len(t.rows))
	for i, row := range t.rows {
		switch row.Kind {
		case RowFile:
			if pass(row.ID) {
				t.tally[i] = 1
			}
		case RowFolder:
			for _, id := range row.Items {
				if pass(id) {
					t.tally[i]++
				}
			}
		}
	}
}

// navigate moves through the tree. It reports whether the level changed, which
// makes a new count necessary.
func (t *treeView) navigate(key string, items []Item) bool {
	row, ok := t.current()
	switch {
	case key == "enter" && ok && row.Kind == RowFolder && len(row.Items) > 0:
		t.level, t.rows, t.scroll = row.Path, nil, scroll{}
		t.rebuild(items)
	case t.level != "" && (key == "esc" || key == "enter" && ok && row.Kind == RowUp):
		left := t.level
		t.level, t.rows, t.scroll = LevelOf(left), nil, scroll{}
		t.rebuild(items)
		t.cursorOn(RowFolder, left, "")
	default:
		t.key(key, len(t.rows))
		return false
	}
	return true
}
