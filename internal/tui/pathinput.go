package tui

import (
	"cmp"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"drop/internal/text"
)

const (
	// maxEntries is how many entries of a folder one completion reads.
	maxEntries = 1000
	// maxMatches is how many of several matches are listed at once.
	maxMatches = 5
	// separators end the folder part of a typed path.
	separators = "/" + string(filepath.Separator)
)

// pathInput is a field for a path, with completion. The transfer screen and the
// settings hold it, show its label and errors, and handle Enter and Esc.
type pathInput struct {
	field textinput.Model
	// listed is set when the entries of folder were asked for.
	listed bool
	// folder is the folder part of the typed path, as it was typed.
	folder string
	// entries are the paths in folder, each one starting with folder.
	entries []string
}

// completionsMsg is the result of reading a folder for a field.
type completionsMsg struct {
	input   *pathInput
	folder  string
	entries []string
}

// newPathInput returns a field that holds typed. With arrows, the up and down
// keys choose a suggestion.
func newPathInput(typed string, arrows bool) *pathInput {
	field := newField()
	field.ShowSuggestions = true
	if !arrows {
		field.KeyMap.NextSuggestion.SetKeys("ctrl+n")
		field.KeyMap.PrevSuggestion.SetKeys("ctrl+p")
	}
	field.SetValue(typed)
	return &pathInput{field: field}
}

// value returns the path as it was typed.
func (p *pathInput) value() string { return p.field.Value() }

// init gives the field the focus.
func (p *pathInput) init() tea.Cmd {
	return tea.Batch(focusField(&p.field), p.complete())
}

// blur takes the focus away. The folder is read again with the next one.
func (p *pathInput) blur() {
	blurField(&p.field)
	p.listed = false
}

func (p *pathInput) update(msg tea.Msg) (transition, tea.Cmd) {
	switch m := msg.(type) {
	case completionsMsg:
		if m.input == p && m.folder == p.folder {
			p.entries = m.entries
			p.suggest()
		}
		return nil, nil
	case tea.PasteMsg:
		msg = tea.PasteMsg{Content: unquote(strings.Trim(m.Content, "\r\n"))}
	}
	before := p.value()
	var cmd tea.Cmd
	p.field, cmd = p.field.Update(msg)
	if p.value() != before {
		cmd = tea.Batch(cmd, p.complete())
	}
	return nil, cmd
}

// complete follows a change of the typed path. It returns the command that
// reads its folder part, when that is another one: a slow disk must not stop
// the screen.
func (p *pathInput) complete() tea.Cmd {
	typed := p.value()
	folder := typed[:strings.LastIndexAny(typed, separators)+1]
	var read tea.Cmd
	switch {
	case typed == "":
		p.listed = false
	case !p.listed || folder != p.folder:
		p.listed, p.folder, p.entries = true, folder, nil
		read = func() tea.Msg { return completionsMsg{p, folder, readEntries(folder)} }
	}
	p.suggest()
	return read
}

// suggest gives the field the entries that can complete the typed path. Hidden
// entries are offered once their dot was typed.
func (p *pathInput) suggest() {
	typed := p.value()
	if typed == "~" {
		p.field.SetSuggestions([]string{"~" + string(filepath.Separator)})
		return
	}
	named := typed[strings.LastIndexAny(typed, separators)+1:] != ""
	var matches []string
	for _, entry := range p.entries {
		if !named && strings.HasPrefix(entry[len(p.folder):], ".") {
			continue
		}
		// The field ignores the case, which is right only on Windows.
		if runtime.GOOS == "windows" || strings.HasPrefix(entry, typed) {
			matches = append(matches, entry)
		}
	}
	p.field.SetSuggestions(matches)
}

// view renders the field and, below it, the list of several matches.
func (p *pathInput) view(width, height int) string {
	lines := []string{fieldView(p.field, width)}
	matches := p.field.MatchedSuggestions()
	if !p.field.Focused() || len(matches) < 2 {
		return lines[0]
	}
	current := p.field.CurrentSuggestionIndex()
	// The field and the position take the other rows.
	rows := max(min(maxMatches, len(matches), height-2), 0)
	first := max(current-rows+1, 0)
	for i := first; i < first+rows; i++ {
		marker, style := "    ", lipgloss.NewStyle()
		if i == current {
			marker, style = "  • ", selectedStyle
		}
		lines = append(lines, style.Render(ansi.Truncate(marker+matches[i][len(p.folder):], width, "…")))
	}
	if rows > 0 && rows < len(matches) {
		position := "    " + text.ScrollPosition(first+1, first+rows, len(matches))
		lines = append(lines, hintStyle.Render(ansi.Truncate(position, width, "…")))
	}
	return strings.Join(lines, "\n")
}

// readEntries returns the paths in folder, the folder part of a typed path, in
// order, with a separator after a folder. It reads at most maxEntries.
func readEntries(folder string) []string {
	dir := cmp.Or(expandHome(folder), ".")
	file, err := os.Open(dir)
	if err != nil {
		return nil
	}
	defer file.Close()
	found, _ := file.ReadDir(maxEntries) // what was read before an error counts
	separator := string(filepath.Separator)
	if folder != "" {
		separator = folder[len(folder)-1:]
	}
	var entries []string
	for _, entry := range found {
		name := entry.Name()
		// Such a name would reach the terminal as it is.
		if name != text.Clean(name) {
			continue
		}
		if isFolder(dir, entry) {
			name += separator
		}
		entries = append(entries, folder+name)
	}
	slices.Sort(entries)
	return entries
}

// isFolder reports whether entry of dir is a folder or a link to one.
func isFolder(dir string, entry fs.DirEntry) bool {
	if entry.IsDir() || entry.Type().IsRegular() {
		return entry.IsDir()
	}
	info, err := os.Stat(filepath.Join(dir, entry.Name()))
	return err == nil && info.IsDir()
}

// resolvePath returns the absolute path that a typed one stands for, and
// whether it is a folder. It fails when nothing exists there. It reads the file
// system, so it is called in a command and not in update.
func resolvePath(typed string) (path string, folder bool, err error) {
	path = expandHome(unquote(typed))
	if path == "" {
		return "", false, fs.ErrNotExist
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return "", false, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", false, err
	}
	return path, info.IsDir(), nil
}

// unquote removes the quotes around a path, as terminals add them to a dropped
// file, with the space outside them.
func unquote(path string) string {
	s := strings.TrimSpace(path)
	if len(s) > 1 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return path
}

// expandHome replaces a leading ~ that stands alone by the home folder.
func expandHome(path string) string {
	rest, found := strings.CutPrefix(path, "~")
	if !found || rest != "" && !os.IsPathSeparator(rest[0]) {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return home + rest
}

// newField returns a text field without focus. Its cursor does not blink, so
// an idle screen needs no timer.
func newField() textinput.Model {
	field := textinput.New()
	styles := field.Styles()
	styles.Cursor.Blink = false
	field.SetStyles(styles)
	blurField(&field)
	return field
}

// focusField and blurField also change the prompt, so that the focus shows
// without the cursor.
func focusField(field *textinput.Model) tea.Cmd {
	field.Prompt = "> "
	return field.Focus()
}

func blurField(field *textinput.Model) {
	field.Prompt = "  "
	field.Blur()
}

// fieldView renders field in one line of at most width columns, scrolled to its
// cursor.
func fieldView(field textinput.Model, width int) string {
	// The prompt and the cursor share the width.
	field.SetWidth(max(width-ansi.StringWidth(field.Prompt)-1, 1))
	// Once scrolled, textinput draws a wrong character of the suggestion.
	if ansi.StringWidth(field.Value()) > field.Width() {
		field.SetSuggestions(nil)
	}
	position := field.Position()
	field.CursorEnd()
	field.SetCursor(position)
	return ansi.Truncate(field.View(), width, "")
}
