package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"drop/internal/config"
	"drop/internal/text"
)

// stored is a configuration with a value of everything the settings show.
func stored(t *testing.T) func(*Deps) {
	return func(d *Deps) {
		err := d.Config.Update(func(c *config.Config) {
			c.DeviceName = "ana"
			c.TransferStats = config.TransferStats{UploadFiles: 1, UploadBytes: 2, DownloadFiles: 3, DownloadBytes: 10 << 20}
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// settings runs test on the settings screen.
func settings(t *testing.T, change func(*Deps), test func(h *harness, s *settingsScreen)) {
	t.Helper()
	drive(t, Start{}, change, func(h *harness) {
		h.do(toSettings)
		test(h, h.app.screen.(*settingsScreen))
	})
}

// goTo moves from the name to an item.
func (h *harness) goTo(item settingsItem) {
	h.t.Helper()
	for range item {
		h.press("down")
	}
}

// typeFolder replaces the content of the folder field and activates Salvar.
func (h *harness) typeFolder(typed string) {
	h.t.Helper()
	h.goTo(itemFolder)
	h.press("ctrl+u")
	h.send(tea.PasteMsg{Content: typed})
	for range itemSave - itemFolder {
		h.press("down")
	}
	h.press("enter")
}

func (h *harness) wantText(want string) {
	h.t.Helper()
	// The text wraps to the width, so the line breaks do not count.
	got := strings.Join(strings.Fields(h.text()), " ")
	if !strings.Contains(got, strings.Join(strings.Fields(want), " ")) {
		h.t.Errorf("screen lacks %q:\n%s", want, h.text())
	}
}

func TestSettingsShowsEverything(t *testing.T) {
	settings(t, stored(t), func(h *harness, _ *settingsScreen) {
		for _, want := range []string{
			text.DisplayName, "> ana", text.DownloadDir, text.DownloadDirEmpty, text.PixKey, text.CopyPixKey,
			text.TransferStats, "Enviados: 1 arquivo, 2 B", "Recebidos: 3 arquivos, 10,0 MB",
			text.ResetStats, text.Save, "esc voltar sem salvar",
		} {
			h.wantText(want)
		}
		h.press("ctrl+u")
		h.wantText(text.DisplayNameEmpty)
	})
}

func TestSettingsSave(t *testing.T) {
	settings(t, stored(t), func(h *harness, s *settingsScreen) {
		h.press("ctrl+u", "b", "i", "a", "space", "enter")
		if s.focus != itemFolder {
			t.Fatalf("focus = %d, want the folder after enter on the name", s.focus)
		}
		h.press("down", "down", "down", "enter")
		h.wantScreen(&menuScreen{})
		if got := s.config.DeviceName(); got != "bia" {
			t.Errorf("name of the next session = %q, want bia", got)
		}
		if got := s.config.Config().DownloadDir; got != "" {
			t.Errorf("folder = %q, want it empty", got)
		}
	})
}

func TestSettingsLeaveWithoutSaving(t *testing.T) {
	settings(t, stored(t), func(h *harness, s *settingsScreen) {
		h.press("x", "esc")
		h.wantScreen(&menuScreen{})
		if got := s.config.Config().DeviceName; got != "ana" {
			t.Errorf("name = %q, want ana", got)
		}
	})
}

func TestSettingsNameLimit(t *testing.T) {
	settings(t, nil, func(h *harness, s *settingsScreen) {
		h.send(tea.PasteMsg{Content: strings.Repeat("é", 50)})
		h.press("x")
		if got := s.name.Value(); got != strings.Repeat("é", nameLimit) {
			t.Errorf("name = %q, want %d characters", got, nameLimit)
		}
	})
}

func TestFolderFieldPathOfAFile(t *testing.T) {
	root := tree(t, "nota.txt")
	settings(t, stored(t), func(h *harness, s *settingsScreen) {
		h.press("x")
		h.typeFolder(root + "/nota.txt")
		h.wantScreen(&settingsScreen{})
		h.wantText(text.ErrNotFolder)
		if s.focus != itemFolder {
			t.Errorf("focus = %d, want the folder field", s.focus)
		}
		if c := s.config.Config(); c.DownloadDir != "" || c.DeviceName != "ana" {
			t.Errorf("stored %q and %q, want nothing new", c.DownloadDir, c.DeviceName)
		}
		h.press("x")
		if strings.Contains(h.text(), text.ErrNotFolder) {
			t.Error("the error stays after the next key")
		}
	})
}

func TestFolderFieldMissingFolder(t *testing.T) {
	root := t.TempDir()
	settings(t, nil, func(h *harness, s *settingsScreen) {
		h.typeFolder(root + "/nada")
		h.wantScreen(&settingsScreen{})
		h.wantText(text.ErrNoFolder)
		if got := s.config.Config().DownloadDir; got != "" {
			t.Errorf("folder = %q, want it empty", got)
		}
	})
}

func TestFolderFieldRelativePath(t *testing.T) {
	root := tree(t, "downloads/")
	t.Chdir(root)
	settings(t, nil, func(h *harness, s *settingsScreen) {
		h.typeFolder("downloads")
		h.wantScreen(&menuScreen{})
		if got, want := s.config.Config().DownloadDir, filepath.Join(root, "downloads"); got != want {
			t.Errorf("folder = %q, want %q", got, want)
		}
	})
}

func TestFolderFieldEmpty(t *testing.T) {
	change := func(d *Deps) {
		if err := d.Config.Update(func(c *config.Config) { c.DownloadDir = "/nada" }); err != nil {
			t.Fatal(err)
		}
	}
	settings(t, change, func(h *harness, s *settingsScreen) {
		h.typeFolder("")
		h.wantScreen(&menuScreen{})
		if got := s.config.Config().DownloadDir; got != "" {
			t.Errorf("folder = %q, want it empty", got)
		}
	})
}

func TestFolderFieldCompletion(t *testing.T) {
	root := tree(t, "Documentos/", "Downloads/")
	change := func(d *Deps) {
		if err := d.Config.Update(func(c *config.Config) { c.DownloadDir = root + "/Doc" }); err != nil {
			t.Fatal(err)
		}
	}
	settings(t, change, func(h *harness, s *settingsScreen) {
		h.goTo(itemFolder)
		h.press("tab")
		if want := root + "/Documentos/"; s.folder.value() != want {
			t.Errorf("folder = %q, want %q", s.folder.value(), want)
		}
		h.press("ctrl+u")
		h.send(tea.PasteMsg{Content: root + "/Do"})
		h.wantText("• Documentos/")
		h.press("down")
		if s.focus != itemCopy {
			t.Errorf("focus = %d, want the arrow keys to move between items", s.focus)
		}
		if strings.Contains(h.text(), "•") {
			t.Errorf("matches are listed without the focus:\n%s", h.text())
		}
	})
}

func TestSettingsCopyPixKey(t *testing.T) {
	settings(t, nil, func(h *harness, _ *settingsScreen) {
		h.goTo(itemCopy)
		h.press("enter")
		h.wantText(text.PixKeyCopied)
		if len(h.copied) != 1 || h.copied[0] != text.PixKey {
			t.Errorf("copied = %q, want the key", h.copied)
		}
	})
}

// wantTotals checks whether the totals are as stored set them, or zero.
func wantTotals(t *testing.T, s *settingsScreen, zero bool) {
	t.Helper()
	if got := s.config.Config().TransferStats; (got == config.TransferStats{}) != zero {
		t.Errorf("totals = %+v, want zero: %v", got, zero)
	}
}

func TestResetTotalsConfirmed(t *testing.T) {
	settings(t, stored(t), func(h *harness, s *settingsScreen) {
		h.goTo(itemReset)
		h.press("enter")
		h.wantText(text.ResetStatsConfirm)
		wantTotals(t, s, false)
		h.press("enter")
		wantTotals(t, s, true)
		h.wantText(text.StatsReset)
		h.wantText("Enviados: 0 arquivos, 0 B")
		h.wantText("Recebidos: 0 arquivos, 0 B")
	})
}

func TestResetTotalsDropped(t *testing.T) {
	settings(t, stored(t), func(h *harness, s *settingsScreen) {
		h.goTo(itemReset)
		h.press("enter", "esc")
		h.wantScreen(&settingsScreen{})
		wantTotals(t, s, false)
		// Moving away drops the request too.
		h.press("enter", "up", "down", "enter")
		h.wantText(text.ResetStatsConfirm)
		wantTotals(t, s, false)
		h.press("esc", "esc")
		h.wantScreen(&menuScreen{})
	})
}

func TestSettingsCannotBeWritten(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	change := func(d *Deps) {
		d.Config = config.Open(config.Options{Dir: file})
	}
	// The part of the message before the detail.
	failed := text.SaveFailed("")
	settings(t, change, func(h *harness, _ *settingsScreen) {
		h.goTo(itemSave)
		h.press("enter")
		h.wantScreen(&settingsScreen{})
		h.wantText(failed)
		h.press("up", "enter", "enter")
		h.wantText(failed)
		if strings.Contains(h.text(), text.StatsReset) {
			t.Error("the screen says that the totals were reset")
		}
	})
}

func TestSettingsViewFits(t *testing.T) {
	root := tree(t, "a1/", "a2/", "a3/", "a4/", "a5/", "a6/", "a7/")
	change := func(d *Deps) {
		stored(t)(d)
		if err := d.Config.Update(func(c *config.Config) { c.DownloadDir = root + "/a" }); err != nil {
			t.Fatal(err)
		}
	}
	settings(t, change, func(h *harness, s *settingsScreen) {
		// What each item must show when it has the focus.
		shown := []string{"ana", "> ", text.CopyPixKey, text.ResetStats, text.Save}
		for item := itemName; item <= itemSave; item++ {
			for _, size := range [][2]int{{1, 1}, {30, 10}, {80, 24}, {200, 60}} {
				view := s.view(size[0], size[1])
				fits(t, view, size[0], size[1])
				h.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				if size[0] >= 30 {
					h.wantText(shown[item])
				}
			}
			h.press("down")
		}
		s.confirming, s.focus = true, itemReset
		h.send(tea.WindowSizeMsg{Width: 30, Height: 10})
		fits(t, s.view(30, 10), 30, 10)
		h.wantText(text.ResetStatsConfirm)
	})
}
