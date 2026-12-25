package config

import (
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"drop/internal/signaling"
)

const testID = "0123456789abcdef0123456789abcdef"

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// readJSON returns the members of the configuration file in dir.
func readJSON(t *testing.T, dir string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(readFile(t, filepath.Join(dir, fileName))), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func fileNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func update(t *testing.T, s *Store, change func(*Config)) {
	t.Helper()
	if err := s.Update(change); err != nil {
		t.Fatal(err)
	}
}

func TestMissingFileGivesDefaultsWithoutBackup(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing", dirName)
	s := Open(Options{Dir: dir})

	got := s.Config()
	want := Config{DeviceID: got.DeviceID}
	if !reflect.DeepEqual(got, want) || s.InMemory() {
		t.Fatalf("config = %+v, in memory %t", got, s.InMemory())
	}
	if names := fileNames(t, dir); !slices.Equal(names, []string{fileName, lockName}) {
		t.Fatalf("files = %v", names)
	}
}

func TestFileLayout(t *testing.T) {
	dir := t.TempDir()
	Open(Options{Dir: dir})

	m := readJSON(t, dir)
	for _, name := range []string{"deviceId", "deviceName", "downloadDir", "transferStats", "cli", "desktop"} {
		if _, ok := m[name]; !ok {
			t.Errorf("no %s in %v", name, m)
		}
	}
	cli, _ := m["cli"].(map[string]any)
	for _, name := range []string{"visitCount", "donationReminderAnchor"} {
		if _, ok := cli[name]; !ok {
			t.Errorf("no cli.%s in %v", name, m)
		}
	}
	desktop, _ := m["desktop"].(map[string]any)
	for _, name := range []string{"visitCount", "donationReminderAnchor", "autoDownload", "pageValues"} {
		if _, ok := desktop[name]; !ok {
			t.Errorf("no desktop.%s in %v", name, m)
		}
	}
}

func TestOpenLeavesValidFileAlone(t *testing.T) {
	dir := t.TempDir()
	content := `{"deviceId":"` + testID + `","deviceName":"Ana"}`
	writeFile(t, filepath.Join(dir, fileName), content)

	s := Open(Options{Dir: dir})

	if got := s.Config(); got.DeviceID != testID || got.DeviceName != "Ana" {
		t.Fatalf("config = %+v", got)
	}
	if got := readFile(t, filepath.Join(dir, fileName)); got != content {
		t.Fatalf("file = %s", got)
	}
}

func TestChangeMadeByTheDesktopApp(t *testing.T) {
	dir := t.TempDir()
	cli := Open(Options{Dir: dir})
	desktop := Open(Options{Dir: dir})
	update(t, desktop, func(c *Config) { c.DownloadDir = "/home/ana/Drop" })

	update(t, cli, func(c *Config) { c.TransferStats.UploadFiles++ })

	got := Open(Options{Dir: dir}).Config()
	if got.DownloadDir != "/home/ana/Drop" || got.TransferStats.UploadFiles != 1 {
		t.Fatalf("config = %+v", got)
	}
	if now := cli.Config(); now.DownloadDir != "/home/ana/Drop" {
		t.Fatalf("running config = %+v", now)
	}
}

func TestValuesOfTheDesktopAppAndUnknownFieldsAreKept(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, fileName), `{
		"deviceId": "`+testID+`",
		"desktop": {"visitCount": 3, "window": [800, 600]},
		"fromNewerVersion": {"a": null, "b": "x"},
		"cli": {"visitCount": 2, "newInCli": true}
	}`)
	s := Open(Options{Dir: dir})

	update(t, s, func(c *Config) { c.DeviceName = "Ana" })
	update(t, s, func(c *Config) { c.CLI.VisitCount++ })

	m := readJSON(t, dir)
	want := map[string]any{
		"desktop": map[string]any{
			"visitCount": 3.0, "donationReminderAnchor": 0.0, "autoDownload": false,
			"pageValues": map[string]any{}, "window": []any{800.0, 600.0},
		},
		"fromNewerVersion": map[string]any{"a": nil, "b": "x"},
		"cli":              map[string]any{"visitCount": 3.0, "donationReminderAnchor": 0.0, "newInCli": true},
		"deviceName":       "Ana",
	}
	for name, value := range want {
		if !reflect.DeepEqual(m[name], value) {
			t.Errorf("%s = %v, want %v", name, m[name], value)
		}
	}
}

func TestDamagedFile(t *testing.T) {
	for name, content := range map[string]string{
		"invalid JSON":  `{"deviceName": "Ana",`,
		"empty":         "",
		"wrong type":    `{"deviceId": 7}`,
		"not an object": `[1, 2]`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, fileName), content)

			s := Open(Options{Dir: dir})
			update(t, s, func(c *Config) { c.DeviceName = "Bia" })

			if got := readFile(t, filepath.Join(dir, fileName+".bak")); got != content {
				t.Fatalf("backup = %q", got)
			}
			if got := readJSON(t, dir)["deviceName"]; got != "Bia" {
				t.Fatalf("deviceName = %v", got)
			}
			if names := fileNames(t, dir); !slices.Equal(names, []string{fileName, fileName + ".bak", lockName}) {
				t.Fatalf("files = %v", names)
			}
		})
	}
}

func TestFileDamagedWhileRunningKeepsTheLastKnownValues(t *testing.T) {
	dir := t.TempDir()
	s := Open(Options{Dir: dir})
	update(t, s, func(c *Config) { c.DeviceName = "Ana" })
	writeFile(t, filepath.Join(dir, fileName), "{")

	update(t, s, func(c *Config) { c.DownloadDir = "/x" })

	got := Open(Options{Dir: dir}).Config()
	if got.DeviceName != "Ana" || got.DownloadDir != "/x" || got.DeviceID != s.Config().DeviceID {
		t.Fatalf("config = %+v", got)
	}
	if got := readFile(t, filepath.Join(dir, fileName+".bak")); got != "{" {
		t.Fatalf("backup = %q", got)
	}
}

func TestSecondStartKeepsTheDeviceIdentifier(t *testing.T) {
	dir := t.TempDir()
	first := Open(Options{Dir: dir}).Config().DeviceID
	second := Open(Options{Dir: dir}).Config().DeviceID

	if len(first) != 32 || first != second {
		t.Fatalf("identifiers = %q, %q", first, second)
	}
	if other := Open(Options{Dir: t.TempDir()}).Config().DeviceID; other == first {
		t.Fatalf("two computers got %q", other)
	}
}

func TestDeviceIdentifierEditedByHand(t *testing.T) {
	for _, bad := range []string{"", "a b", "ação", string(make([]byte, 65))} {
		dir := t.TempDir()
		data, err := json.Marshal(Config{DeviceID: bad, DeviceName: "Ana"})
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, fileName), string(data))

		got := Open(Options{Dir: dir}).Config()

		hello := signaling.Hello{V: signaling.ProtocolVersion, Kind: signaling.KindCLI, DeviceID: got.DeviceID}
		if _, err := hello.Normalize(); err != nil {
			t.Errorf("%q replaced by %q: %v", bad, got.DeviceID, err)
		}
		if got.DeviceName != "Ana" || readJSON(t, dir)["deviceId"] != got.DeviceID {
			t.Errorf("%q: config = %+v", bad, got)
		}
	}
}

func TestValueThatCannotBeEncodedIsDroppedAlone(t *testing.T) {
	o := testOptions(t)
	s := Open(o)
	s.AddUpload(5)

	err := s.Update(func(c *Config) { c.DeviceName, c.DownloadDir = "Bia", "/\xff" })

	if err == nil || s.InMemory() {
		t.Fatalf("error %v, in memory %t", err, s.InMemory())
	}
	update(t, s, func(c *Config) { c.CLI.CountStart() })
	got := Open(o).Config()
	if got.DownloadDir != "" || got.DeviceName != "" || got.TransferStats.UploadFiles != 1 || got.CLI.VisitCount != 1 {
		t.Fatalf("config = %+v", got)
	}
}

// testOptions returns options that touch nothing of this computer. Only the
// delayed writing uses the real clock; tests that need it run in synctest.
func testOptions(t *testing.T) Options {
	t.Helper()
	return Options{
		Dir:      t.TempDir(),
		Home:     t.TempDir(),
		Getenv:   func(string) string { return "" },
		Hostname: func() (string, error) { return "notebook-ana", nil },
	}
}

func TestDeviceName(t *testing.T) {
	named := func(name string, err error) func() (string, error) {
		return func() (string, error) { return name, err }
	}
	for _, test := range []struct {
		name, stored string
		hostname     func() (string, error)
		want         string
	}{
		{"name set", "Ana", named("notebook-ana", nil), "Ana"},
		{"no name set", "", named("notebook-ana", nil), "notebook-ana"},
		{"only spaces", "  ", named("notebook-ana", nil), "notebook-ana"},
		{"computer name unreadable", "", named("", errors.New("no")), "Drop"},
		{"computer name empty", "", named("", nil), "Drop"},
	} {
		t.Run(test.name, func(t *testing.T) {
			o := testOptions(t)
			o.Hostname = test.hostname
			s := Open(o)
			update(t, s, func(c *Config) { c.DeviceName = test.stored })

			if got := s.DeviceName(); got != test.want {
				t.Fatalf("DeviceName() = %q, want %q", got, test.want)
			}
		})
	}
}

func storedTotals(o Options) TransferStats {
	return Open(o).Config().TransferStats
}

func TestCompletedDownload(t *testing.T) {
	o := testOptions(t)
	synctest.Test(t, func(t *testing.T) {
		s := Open(o)

		s.AddDownload(10 << 20)
		if err := s.Flush(); err != nil {
			t.Fatal(err)
		}

		want := TransferStats{DownloadBytes: 10 << 20, DownloadFiles: 1}
		if got := storedTotals(o); got != want {
			t.Fatalf("totals = %+v", got)
		}
		// The delayed write finds nothing to add a second time.
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if got := storedTotals(o); got != want {
			t.Fatalf("totals = %+v", got)
		}
	})
}

func TestTotalsAreWrittenTogetherAfterADelay(t *testing.T) {
	o := testOptions(t)
	synctest.Test(t, func(t *testing.T) {
		s := Open(o)

		for range 100 {
			s.AddUpload(3)
		}
		s.AddDownload(0)

		want := TransferStats{UploadBytes: 300, UploadFiles: 100, DownloadFiles: 1}
		if got := s.Config().TransferStats; got != want {
			t.Fatalf("totals in memory = %+v", got)
		}
		time.Sleep(time.Second - time.Millisecond)
		synctest.Wait()
		if got := storedTotals(o); got != (TransferStats{}) {
			t.Fatalf("stored before the delay = %+v", got)
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if got := storedTotals(o); got != want {
			t.Fatalf("stored = %+v", got)
		}
		if got := s.Config().TransferStats; got != want {
			t.Fatalf("totals in memory = %+v", got)
		}

		s.AddUpload(1)
		time.Sleep(time.Second)
		synctest.Wait()
		if got := storedTotals(o).UploadFiles; got != 101 {
			t.Fatalf("uploadFiles = %d", got)
		}
	})
}

func TestTotalsAreAddedToThoseOfOtherProcesses(t *testing.T) {
	o := testOptions(t)
	cli, desktop := Open(o), Open(o)
	desktop.AddUpload(5)
	if err := desktop.Flush(); err != nil {
		t.Fatal(err)
	}
	update(t, desktop, func(c *Config) { c.DownloadDir = "/home/ana/Drop" })

	cli.AddUpload(7)
	if err := cli.Flush(); err != nil {
		t.Fatal(err)
	}

	got := Open(o).Config()
	want := TransferStats{UploadBytes: 12, UploadFiles: 2}
	if got.TransferStats != want || got.DownloadDir != "/home/ana/Drop" {
		t.Fatalf("config = %+v", got)
	}
}

func TestResetDropsTheTotalsCountedBefore(t *testing.T) {
	o := testOptions(t)
	synctest.Test(t, func(t *testing.T) {
		s := Open(o)
		s.AddUpload(5)

		update(t, s, func(c *Config) { c.TransferStats = TransferStats{} })
		time.Sleep(time.Second)
		synctest.Wait()

		if got := storedTotals(o); got != (TransferStats{}) {
			t.Fatalf("totals = %+v", got)
		}
	})
}

// Failed and cancelled transfers and texts are not counted because the caller
// adds completed files alone: the pending totals hold nothing else.
func TestCancelledDownloadIsNotCounted(t *testing.T) {
	o := testOptions(t)
	s := Open(o)
	s.AddDownload(100) // completed; the one cancelled after it is not added

	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	if got, want := storedTotals(o), (TransferStats{DownloadBytes: 100, DownloadFiles: 1}); got != want {
		t.Fatalf("totals = %+v", got)
	}
}

func TestStartsAreCounted(t *testing.T) {
	o := testOptions(t)
	update(t, Open(o), func(c *Config) { c.CLI.CountStart() })
	update(t, Open(o), func(c *Config) { c.CLI.CountStart() })

	if got := Open(o).Config().CLI.VisitCount; got != 2 {
		t.Fatalf("visitCount = %d", got)
	}
}

func TestStartsOfTheDesktopAppDoNotCount(t *testing.T) {
	o := testOptions(t)
	writeFile(t, filepath.Join(o.Dir, fileName),
		`{"deviceId":"`+testID+`","desktop":{"visitCount":25,"donationReminderAnchor":0}}`)

	if got := Open(o).Config().CLI; got.VisitCount != 0 || got.ReminderDue() {
		t.Fatalf("cli = %+v", got)
	}
}

func TestReminderDueEvery25Starts(t *testing.T) {
	var p Program
	start := func(n int) {
		for p.VisitCount < n {
			p.CountStart()
		}
	}

	start(24)
	if p.ReminderDue() {
		t.Fatal("due at start 24")
	}
	start(25)
	if !p.ReminderDue() {
		t.Fatal("not due at start 25")
	}
	start(30)
	if !p.ReminderDue() {
		t.Fatal("did not stay due")
	}
	p.CloseReminder()
	start(54)
	if p.ReminderDue() {
		t.Fatal("due at start 54")
	}
	start(55)
	if !p.ReminderDue() {
		t.Fatal("not due at start 55")
	}
}

func TestOneReminderAfterSeveralIntervals(t *testing.T) {
	var p Program
	for range 60 {
		p.CountStart()
	}
	if !p.ReminderDue() {
		t.Fatal("not due")
	}

	p.CloseReminder()

	if p.ReminderDue() {
		t.Fatal("due again at once")
	}
}
