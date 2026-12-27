package desktop

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"drop/internal/text"
)

const (
	menuID = "br.com.lzart.drop"
	// menuMark tells the entry that Drop wrote from one of somebody else.
	menuMark   = "X-Drop-Entry=true"
	wmClassKey = "StartupWMClass="
)

var errForeignEntry = errors.New("desktop: the menu entry or its icon was not written by Drop")

// execQuoting escapes a path inside the quotes of an Exec key. A backslash
// escapes the characters ", `, $ and \ there, every backslash is doubled once
// more because it is in the value of a key, and % is written twice.
var execQuoting = strings.NewReplacer(`\`, `\\\\`, `"`, `\\"`, "`", "\\\\`", `$`, `\\$`, `%`, `%%`)

// MenuEntry is the entry of Drop in the applications menu of one user: a desktop
// entry and its icon. It changes only an entry that it wrote itself, and an icon
// only with such an entry.
type MenuEntry struct {
	// DataDir is the data directory of the user: XDG_DATA_HOME or
	// ~/.local/share.
	DataDir string
	// Executable is the absolute path of the running program.
	Executable string
	// Icon is a PNG of 512 by 512 pixels.
	Icon []byte
	// WMClass is the StartupWMClass of the window. It is left out when empty, as
	// when the app has no window of its own.
	WMClass string
}

// Exists reports whether the entry of Drop is in the menu.
func (m MenuEntry) Exists() bool {
	_, err := m.read()
	return err == nil
}

// Write adds the entry and its icon, or replaces those of Drop.
func (m MenuEntry) Write() error {
	_, err := m.read()
	if errors.Is(err, fs.ErrNotExist) {
		err = m.checkIcon()
	}
	if err != nil {
		return err
	}
	exec, err := m.execLine()
	if err != nil {
		return err
	}
	lines := []string{
		"[Desktop Entry]",
		"Type=Application",
		"Name=" + text.AppName,
		"Comment=" + text.MenuEntryComment,
		exec,
		"Icon=" + menuID,
		"Terminal=false",
		"Categories=Network;FileTransfer;",
		// Every file is of this type or of one below it.
		"MimeType=application/octet-stream;",
		menuMark,
	}
	if m.WMClass != "" {
		lines = append(lines, wmClassKey+m.WMClass)
	}
	// The icon comes first, so that an entry never lacks it.
	if err := writeMenuFile(m.iconPath(), m.Icon); err != nil {
		return err
	}
	return writeMenuFile(m.entryPath(), []byte(strings.Join(lines, "\n")+"\n"))
}

// Remove deletes the entry and its icon. Without an entry it does nothing.
func (m MenuEntry) Remove() error {
	_, err := m.read()
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	// The entry goes last, so that a failure can be repeated.
	if err := os.Remove(m.iconPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("desktop: menu icon: %w", err)
	}
	if err := os.Remove(m.entryPath()); err != nil {
		return fmt.Errorf("desktop: menu entry: %w", err)
	}
	return nil
}

// Correct writes the entry again when it starts another program than
// Executable, which has then been moved, or when its StartupWMClass is not
// WMClass, as after another browser showed the window. A run without a window
// keeps the class that the entry has. Correct adds no entry.
func (m MenuEntry) Correct() error {
	lines, err := m.read()
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errForeignEntry) {
		return nil
	}
	if err != nil {
		return err
	}
	var class string
	for _, line := range lines {
		if value, ok := strings.CutPrefix(line, wmClassKey); ok {
			class = value
		}
	}
	m.WMClass = cmp.Or(m.WMClass, class)
	exec, err := m.execLine()
	if err != nil || slices.Contains(lines, exec) && class == m.WMClass {
		return err
	}
	return m.Write()
}

// checkIcon is for Write without an entry: it fails with errForeignEntry when
// an icon other than Icon is where that of Drop goes.
func (m MenuEntry) checkIcon() error {
	data, err := os.ReadFile(m.iconPath())
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("desktop: menu icon: %w", err)
	case !bytes.Equal(data, m.Icon):
		return errForeignEntry
	}
	return nil
}

// read returns the lines of the entry. It fails with fs.ErrNotExist without one
// and with errForeignEntry for one that Drop did not write.
func (m MenuEntry) read() ([]string, error) {
	if !filepath.IsAbs(m.DataDir) {
		return nil, fmt.Errorf("desktop: menu entry: the data directory %q is not absolute", m.DataDir)
	}
	data, err := os.ReadFile(m.entryPath())
	if err != nil {
		return nil, fmt.Errorf("desktop: menu entry: %w", err)
	}
	lines := strings.Split(string(data), "\n")
	if !slices.Contains(lines, menuMark) {
		return nil, errForeignEntry
	}
	return lines, nil
}

// execLine returns the Exec key, quoted as the Desktop Entry Specification asks.
// It refuses the paths that an entry cannot name.
func (m MenuEntry) execLine() (string, error) {
	path := m.Executable
	if !filepath.IsAbs(path) || !utf8.ValidString(path) || strings.ContainsFunc(path, unicode.IsControl) ||
		strings.Contains(path, "=") {
		return "", fmt.Errorf("desktop: the menu cannot start %q", path)
	}
	program := `"` + execQuoting.Replace(path) + `"`
	// GLib looks the program up as it is written, with %% for %, finds nothing
	// and ignores the entry. It does find env, which then gets the right path.
	if strings.Contains(path, "%") {
		program = "env " + program
	}
	return "Exec=" + program + " %F", nil
}

func (m MenuEntry) entryPath() string {
	return filepath.Join(m.DataDir, "applications", menuID+".desktop")
}

func (m MenuEntry) iconPath() string {
	return filepath.Join(m.DataDir, "icons", "hicolor", "512x512", "apps", menuID+".png")
}

// writeMenuFile replaces the file at path in one step.
func writeMenuFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("desktop: menu entry: %w", err)
	}
	f, err := os.CreateTemp(dir, ".drop-*.tmp")
	if err != nil {
		return fmt.Errorf("desktop: menu entry: %w", err)
	}
	_, err = f.Write(data)
	err = errors.Join(err, f.Chmod(0o644), f.Close())
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return fmt.Errorf("desktop: menu entry: %w", err)
	}
	return nil
}
