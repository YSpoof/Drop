package config

import (
	"maps"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"drop/internal/build"
)

func TestFileOfAnOlderCLI(t *testing.T) {
	// An older command-line client wrote the first file before the desktop app
	// ever ran, and rewrote the second one, whose member desktop it only kept.
	const shared = `"deviceId": "` + testID + `",
		"deviceName": "Ana",
		"downloadDir": "/home/ana/Drop",
		"transferStats": {"uploadBytes": 1, "downloadBytes": 2, "uploadFiles": 3, "downloadFiles": 4},
		"cli": {"visitCount": 7, "donationReminderAnchor": 5}`
	values := Config{
		DeviceID:      testID,
		DeviceName:    "Ana",
		DownloadDir:   "/home/ana/Drop",
		TransferStats: TransferStats{UploadBytes: 1, DownloadBytes: 2, UploadFiles: 3, DownloadFiles: 4},
		CLI:           Program{VisitCount: 7, DonationReminderAnchor: 5},
	}
	for _, test := range []struct {
		name, desktop string
		want          Desktop
		kept          any // the member future of desktop
	}{
		{name: "without desktop"},
		{name: "desktop null", desktop: `, "desktop": null`},
		{
			name: "with desktop",
			desktop: `, "desktop": {"visitCount": 30, "donationReminderAnchor": 4, "autoDownload": true,
				"pageValues": {"firstRun": "done"}, "future": [1]}`,
			want: Desktop{
				Program:      Program{VisitCount: 30, DonationReminderAnchor: 4},
				AutoDownload: true,
				PageValues:   map[string]string{"firstRun": "done"},
			},
			kept: []any{1.0},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, fileName), "{\n"+shared+test.desktop+"\n}\n")
			s := Open(Options{Dir: dir})

			update(t, s, func(c *Config) { c.CLI.CountStart() })

			got := Open(Options{Dir: dir}).Config()
			want := values
			want.CLI.VisitCount++
			want.Desktop = test.want
			if !maps.Equal(got.Desktop.PageValues, want.Desktop.PageValues) {
				t.Errorf("page values = %v", got.Desktop.PageValues)
			}
			got.Desktop.PageValues, want.Desktop.PageValues = nil, nil
			got.Desktop.Unknown = nil // checked below
			if !reflect.DeepEqual(got, want) {
				t.Errorf("config = %+v, want %+v", got, want)
			}
			desktop, _ := readJSON(t, dir)["desktop"].(map[string]any)
			if !reflect.DeepEqual(desktop["future"], test.kept) {
				t.Errorf("desktop = %v", desktop)
			}
		})
	}
}

func TestReminderOfTheDesktopApp(t *testing.T) {
	o := testOptions(t)
	start := func(n int, program func(*Config) *Program) {
		for range n {
			update(t, Open(o), func(c *Config) { program(c).CountStart() })
		}
	}
	cli := func(c *Config) *Program { return &c.CLI }
	app := func(c *Config) *Program { return &c.Desktop.Program }
	due := func() (bool, bool) {
		cfg := Open(o).Config()
		return cfg.CLI.ReminderDue(), cfg.Desktop.ReminderDue()
	}

	start(24, cli)
	start(1, app)
	if c, a := due(); c || a {
		t.Fatalf("own count: due for CLI %t, for the app %t", c, a)
	}

	start(24, app)
	if c, a := due(); c || !a {
		t.Fatalf("start 25 of the app: due for CLI %t, for the app %t", c, a)
	}

	update(t, Open(o), func(c *Config) { c.Desktop.CloseReminder() })
	if c, a := due(); c || a {
		t.Fatalf("closed: due for CLI %t, for the app %t", c, a)
	}
}

func TestAutoDownloadIsKept(t *testing.T) {
	o := testOptions(t)

	update(t, Open(o), func(c *Config) { c.Desktop.AutoDownload = true })

	if !Open(o).Config().Desktop.AutoDownload {
		t.Fatal("autoDownload is off")
	}
}

// setPageValue stores a value as the desktop app does.
func setPageValue(t *testing.T, s *Store, key, value string) (ok bool) {
	t.Helper()
	update(t, s, func(c *Config) { ok = c.Desktop.SetPageValue(key, value) })
	return ok
}

func TestPageValuesLastUntilTheNextStart(t *testing.T) {
	o := testOptions(t)
	s := Open(o)
	setPageValue(t, s, "firstRun", "done")
	setPageValue(t, s, "notify", "on")
	setPageValue(t, s, "notify", "off")

	got := Open(o).Config().Desktop.PageValues

	if want := map[string]string{"firstRun": "done", "notify": "off"}; !maps.Equal(got, want) {
		t.Fatalf("page values = %v", got)
	}
}

func TestPageValueLengths(t *testing.T) {
	for _, test := range []struct {
		name       string
		key, value int // in bytes
		want       bool
	}{
		{"at both limits", MaxPageKeyBytes, MaxPageValueBytes, true},
		{"key too long", MaxPageKeyBytes + 1, 1, false},
		{"value too long", 1, MaxPageValueBytes + 1, false},
		{"value of 2000 bytes", 1, 2000, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			o := testOptions(t)
			s := Open(o)
			setPageValue(t, s, "a", "old")
			key, value := strings.Repeat("k", test.key), strings.Repeat("v", test.value)

			if got := setPageValue(t, s, key, value); got != test.want {
				t.Fatalf("SetPageValue = %t", got)
			}

			want := map[string]string{"a": "old"}
			if test.want {
				want[key] = value
			}
			if got := Open(o).Config().Desktop.PageValues; !maps.Equal(got, want) {
				t.Fatalf("page values = %v", got)
			}
		})
	}
}

func TestPageValueCount(t *testing.T) {
	o := testOptions(t)
	s := Open(o)
	for i := range MaxPageValues {
		if !setPageValue(t, s, strconv.Itoa(i), "x") {
			t.Fatalf("value %d refused", i)
		}
	}

	if setPageValue(t, s, "one more", "x") {
		t.Error("key 33 stored")
	}
	if !setPageValue(t, s, "0", "y") {
		t.Error("stored key refused")
	}

	got := Open(o).Config().Desktop.PageValues
	if len(got) != MaxPageValues || got["0"] != "y" {
		t.Fatalf("page values = %v", got)
	}
}

func TestCopyOfThePageValuesDoesNotChange(t *testing.T) {
	s := Open(testOptions(t))
	setPageValue(t, s, "a", "1")
	before := s.Config().Desktop.PageValues

	setPageValue(t, s, "b", "2")

	if want := map[string]string{"a": "1"}; !maps.Equal(before, want) {
		t.Fatalf("earlier copy = %v", before)
	}
}

func TestUpdateNoticeOfTheDesktopApp(t *testing.T) {
	for _, test := range []struct{ goos, want string }{
		{"linux", "https://drop.lzart.com.br/downloads/Drop-linux_x64"},
		{"windows", "https://drop.lzart.com.br/downloads/Drop-win_x64.exe"},
	} {
		s, err := parse("")
		if err != nil {
			t.Fatal(err)
		}
		if got := s.AppDownloadLink(test.goos); got != test.want {
			t.Errorf("AppDownloadLink(%q) = %q, want %q", test.goos, got, test.want)
		}
	}
	// The app and the CLI have one release number.
	if !UpdateAvailable(build.ClientVersion+1) || UpdateAvailable(build.ClientVersion-1) {
		t.Error("update notice for the wrong release")
	}
}
