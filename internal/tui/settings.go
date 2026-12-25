package tui

import (
	"errors"
	"io/fs"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"drop/internal/config"
	"drop/internal/text"
)

// nameLimit is the longest device name.
const nameLimit = 40

// settingsItem is a part of the settings that the arrow keys move to.
type settingsItem int

const (
	itemName settingsItem = iota
	itemFolder
	itemCopy
	itemReset
	itemSave
)

// settingsScreen shows and changes the configuration.
type settingsScreen struct {
	*services
	name   textinput.Model
	folder *pathInput
	focus  settingsItem
	// confirming is set after the first Enter on the reset of the totals.
	confirming bool
	// message is the result of the last action, shown at the focused item.
	message string
	failed  bool
}

// folderCheckedMsg is the result of checking the folder field for Salvar.
type folderCheckedMsg struct {
	screen *settingsScreen
	// name and folder are what is to be stored.
	name, folder string
	// problem says why the folder cannot be stored, or is "".
	problem string
}

func newSettingsScreen(s *services) *settingsScreen {
	cfg := s.config.Config()
	name := newField()
	name.CharLimit = nameLimit
	name.SetValue(cfg.DeviceName)
	return &settingsScreen{services: s, name: name, folder: newPathInput(cfg.DownloadDir, false)}
}

func (s *settingsScreen) init() tea.Cmd { return s.move(itemName) }

func (s *settingsScreen) update(msg tea.Msg) (transition, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return s.key(msg)
	case tea.PasteMsg:
		s.message = ""
		return nil, s.edit(msg)
	case folderCheckedMsg:
		if msg.screen == s {
			return s.save(msg)
		}
		return nil, nil
	case copiedMsg:
		s.message, s.failed = msg.status, msg.failed
		return nil, nil
	default:
		// Messages of the fields themselves, such as the entries of a folder.
		var cmd tea.Cmd
		s.name, cmd = s.name.Update(msg)
		_, read := s.folder.update(msg)
		return nil, tea.Batch(cmd, read)
	}
}

func (s *settingsScreen) key(msg tea.KeyPressMsg) (transition, tea.Cmd) {
	s.message = ""
	switch msg.String() {
	case "esc":
		if !s.confirming {
			return toMenu, nil
		}
		s.confirming = false
		return nil, nil
	case "up":
		return nil, s.move(s.focus - 1)
	case "down":
		return nil, s.move(s.focus + 1)
	case "enter":
		return nil, s.enter()
	default:
		return nil, s.edit(msg)
	}
}

// move gives the focus to an item, or to the first or last one beyond them.
func (s *settingsScreen) move(to settingsItem) tea.Cmd {
	blurField(&s.name)
	s.folder.blur()
	s.focus, s.confirming = min(max(to, itemName), itemSave), false
	switch s.focus {
	case itemName:
		return focusField(&s.name)
	case itemFolder:
		return s.folder.init()
	default:
		return nil
	}
}

// edit gives a key or a paste to the focused field.
func (s *settingsScreen) edit(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	switch s.focus {
	case itemName:
		s.name, cmd = s.name.Update(msg)
	case itemFolder:
		_, cmd = s.folder.update(msg)
	}
	return cmd
}

// enter activates the focused item. On a field it goes to the next one.
func (s *settingsScreen) enter() tea.Cmd {
	switch s.focus {
	case itemCopy:
		return s.copy(text.PixKey, text.PixKeyCopied, text.CopyPixFailed)
	case itemReset:
		s.reset()
		return nil
	case itemSave:
		return s.check()
	default:
		return s.move(s.focus + 1)
	}
}

// reset sets the totals to zero when it is asked for the second time.
func (s *settingsScreen) reset() {
	s.confirming = !s.confirming
	if s.confirming {
		return
	}
	if s.store(func(c *config.Config) { c.TransferStats = config.TransferStats{} }) {
		s.message, s.failed = text.StatsReset, false
	}
}

// check reads the file system for Salvar in a command, since the folder can be
// on a disk that does not answer.
func (s *settingsScreen) check() tea.Cmd {
	checked := folderCheckedMsg{screen: s, name: strings.TrimSpace(s.name.Value())}
	typed := s.folder.value()
	return func() tea.Msg {
		if strings.TrimSpace(typed) == "" {
			return checked
		}
		path, folder, err := resolvePath(typed)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			checked.problem = text.ErrNoFolder
		case err != nil:
			checked.problem = text.SaveFailed(err.Error())
		case !folder:
			checked.problem = text.ErrNotFolder
		default:
			checked.folder = path
		}
		return checked
	}
}

// save stores a checked name and folder and leaves the screen.
func (s *settingsScreen) save(checked folderCheckedMsg) (transition, tea.Cmd) {
	if checked.problem != "" {
		cmd := s.move(itemFolder)
		s.message, s.failed = checked.problem, true
		return nil, cmd
	}
	if !s.store(func(c *config.Config) { c.DeviceName, c.DownloadDir = checked.name, checked.folder }) {
		return nil, nil
	}
	return toMenu, nil
}

// store changes the configuration and reports whether it was written. When not,
// the screen shows why.
func (s *settingsScreen) store(change func(*config.Config)) bool {
	err := s.config.Update(change)
	if err != nil {
		s.message, s.failed = text.SaveFailed(err.Error()), true
	}
	return err == nil
}

// view renders the settings, scrolled so that the focused item is visible.
func (s *settingsScreen) view(width, height int) string {
	footer := strings.Split(wrapKeys(text.SettingsKeys, width), "\n")
	if len(footer) > height/3 {
		footer = nil
	}
	rows := height - len(footer)

	var lines []string
	// from and to are the lines of the focused item.
	var from, to int
	plain := lipgloss.NewStyle()
	put := func(style lipgloss.Style, content string) {
		for line := range strings.SplitSeq(ansi.Wrap(content, width, ""), "\n") {
			lines = append(lines, style.Render(line))
		}
	}
	block := func(item settingsItem, content func()) {
		start := len(lines)
		content()
		if item != s.focus {
			return
		}
		if s.confirming {
			put(hintStyle, text.ResetStatsConfirm)
		}
		if s.message != "" {
			style := plain
			if s.failed {
				style = errorStyle
			}
			put(style, s.message)
		}
		from, to = start, len(lines)
	}
	button := func(item settingsItem, label string) {
		if item == s.focus {
			put(selectedStyle, "> "+label)
		} else {
			put(plain, "  "+label)
		}
	}

	lines = append(lines, title(text.MenuSettings, width), "")
	block(itemName, func() {
		put(titleStyle, text.DisplayName)
		lines = append(lines, fieldView(s.name, width))
		if s.name.Value() == "" {
			put(hintStyle, "  "+text.DisplayNameEmpty)
		}
	})
	block(itemFolder, func() {
		put(titleStyle, text.DownloadDir)
		// The label and a message take two of the rows.
		lines = append(lines, strings.Split(s.folder.view(width, rows-2), "\n")...)
		if s.folder.value() == "" {
			put(hintStyle, "  "+text.DownloadDirEmpty)
		}
	})
	lines = append(lines, "")
	block(itemCopy, func() {
		put(titleStyle, text.PixKeyLabel)
		put(plain, text.PixKey)
		button(itemCopy, text.CopyPixKey)
	})
	lines = append(lines, "")
	block(itemReset, func() {
		stats := s.config.Config().TransferStats
		put(titleStyle, text.TransferStats)
		put(plain, text.StatsSent(stats.UploadFiles, stats.UploadBytes))
		put(plain, text.StatsReceived(stats.DownloadFiles, stats.DownloadBytes))
		button(itemReset, text.ResetStats)
	})
	lines = append(lines, "")
	block(itemSave, func() { button(itemSave, text.Save) })
	lines = append(lines, "")

	first := min(from, max(to-rows, 0))
	visible := lines[first:min(first+rows, len(lines))]
	return strings.Join(append(visible, footer...), "\n")
}
