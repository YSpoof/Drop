// Package config holds what the command-line client and the desktop app share:
// the configuration file, the default download folder and the addresses that
// follow from the signaling server.
//
// Both programs may run at once. Each change reads the file again and replaces
// it in one step, while it holds the lock of config.lock beside the file, so no
// change of the other program is lost. A program that cannot take the lock goes
// on without it. A file that cannot be read or written does not stop the run:
// the changes stay in memory and are saved with a later one.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"drop/internal/filelock"
)

const (
	dirName  = "Drop"
	fileName = "config.json"
	lockName = "config.lock"
	// lockWait is how long a program waits for the lock of another one before it
	// goes on without it: a stuck program must not block this one.
	lockWait  = 2 * time.Second
	lockRetry = 2 * time.Millisecond
	// inUseWait is how long reading or replacing a file is tried again while
	// another program has it open.
	inUseWait  = time.Second
	inUseRetry = 10 * time.Millisecond
	// defaultName is shown to the peer when the computer's name is unknown.
	defaultName = "Drop"
	// totalsDelay is how long counted transfers wait to be written together.
	totalsDelay = time.Second
	// reminderInterval is the number of starts between two donation reminders.
	reminderInterval = 25
)

var (
	// deviceIDPattern is the rule of the signaling server for a deviceId.
	deviceIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	errNoDir        = errors.New("no configuration directory")
)

// Config is the content of the configuration file. Its zero value holds the
// defaults.
type Config struct {
	DeviceID      string        `json:"deviceId"`
	DeviceName    string        `json:"deviceName"`
	DownloadDir   string        `json:"downloadDir"`
	TransferStats TransferStats `json:"transferStats"`
	CLI           Program       `json:"cli"`
	Desktop       Desktop       `json:"desktop"`
	// Unknown keeps the members this version does not know.
	Unknown jsontext.Value `json:",embed"`
}

// TransferStats counts the files that were transferred completely.
type TransferStats struct {
	UploadBytes   int64 `json:"uploadBytes"`
	DownloadBytes int64 `json:"downloadBytes"`
	UploadFiles   int64 `json:"uploadFiles"`
	DownloadFiles int64 `json:"downloadFiles"`
}

func (t *TransferStats) add(more TransferStats) {
	t.UploadBytes += more.UploadBytes
	t.DownloadBytes += more.DownloadBytes
	t.UploadFiles += more.UploadFiles
	t.DownloadFiles += more.DownloadFiles
}

// Program holds the values that belong to one of the programs alone.
type Program struct {
	VisitCount             int `json:"visitCount"`
	DonationReminderAnchor int `json:"donationReminderAnchor"`
	// Unknown keeps the members this version does not know.
	Unknown jsontext.Value `json:",embed"`
}

// CountStart counts one start that shows the program to the user: the
// interactive mode of the command-line client, or a page of the desktop app.
func (p *Program) CountStart() {
	p.VisitCount++
}

// ReminderDue reports whether the donation reminder is due. It stays due until
// CloseReminder.
func (p Program) ReminderDue() bool {
	return p.VisitCount-p.DonationReminderAnchor >= reminderInterval
}

// CloseReminder makes the reminder due again 25 starts from now.
func (p *Program) CloseReminder() {
	p.DonationReminderAnchor = p.VisitCount
}

// Options replaces what the package takes from this computer. A zero field
// means the real value.
type Options struct {
	// Dir is the directory that holds the configuration file.
	Dir string
	// Home is the home folder of the user.
	Home string
	// Getenv reads an environment variable.
	Getenv func(string) string
	// Hostname returns the name of the computer.
	Hostname func() (string, error)
	// AfterFunc calls f in its own goroutine after d.
	AfterFunc func(d time.Duration, f func())
}

func (o Options) withDefaults() Options {
	if o.Dir == "" {
		if base, err := baseDir(); err == nil {
			o.Dir = filepath.Join(base, dirName)
		}
	}
	if o.Home == "" {
		o.Home, _ = os.UserHomeDir() // empty when unknown
	}
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	if o.Hostname == nil {
		o.Hostname = os.Hostname
	}
	if o.AfterFunc == nil {
		o.AfterFunc = func(d time.Duration, f func()) { time.AfterFunc(d, f) }
	}
	return o
}

// Store is the configuration file of one run. It is safe for concurrent use.
// When the file cannot be read or written, it keeps the changes in memory.
type Store struct {
	options Options
	path    string // empty without a configuration directory

	mu      sync.Mutex
	saved   Config // the last content read from or written to the file
	current Config // saved with the unsaved changes
	unsaved []func(*Config)
	counted TransferStats // transfers that are not yet part of current
	err     error         // why the last access to the file failed
}

// Open reads the configuration. It creates and saves a device identifier when
// the file holds no valid one. It never fails: see InMemory.
func Open(o Options) *Store {
	s := &Store{options: o.withDefaults()}
	if dir := s.options.Dir; dir != "" {
		s.path = filepath.Join(dir, fileName)
	}
	_, s.err = s.load()
	s.current = s.saved
	if !deviceIDPattern.MatchString(s.current.DeviceID) {
		_ = s.save() // InMemory reports the failure.
	}
	return s
}

// Config returns the configuration as this run knows it, including the counted
// transfers that are still to be written.
func (s *Store) Config() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.current
	cfg.TransferStats.add(s.counted)
	return cfg
}

// DeviceName returns the name shown to the peer: the configured one, else the
// name of the computer, else Drop.
func (s *Store) DeviceName() string {
	if name := strings.TrimSpace(s.Config().DeviceName); name != "" {
		return name
	}
	if name, err := s.options.Hostname(); err == nil && name != "" {
		return name
	}
	return defaultName
}

// InMemory reports whether the last access to the file failed, so that the
// changes of this run are not saved.
func (s *Store) InMemory() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err != nil
}

// Update changes the configuration: it reads the file again, applies change and
// replaces the file. When that fails, it returns the error, keeps the change for
// this run and saves it with the next one, so change may be called more than
// once. A change whose result cannot be written, such as a path that is not
// valid UTF-8, is dropped and returns an error. change must not call methods of
// the store.
func (s *Store) Update(change func(*Config)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.update(change)
}

// AddUpload adds one file that was sent completely to the totals. They are
// written together, one second after the first of them or by Flush.
func (s *Store) AddUpload(size int64) {
	s.count(TransferStats{UploadBytes: size, UploadFiles: 1})
}

// AddDownload adds one file that was received completely to the totals. See
// AddUpload.
func (s *Store) AddDownload(size int64) {
	s.count(TransferStats{DownloadBytes: size, DownloadFiles: 1})
}

// Flush writes what is not yet saved. Call it before the program ends.
func (s *Store) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.counted == (TransferStats{}) && len(s.unsaved) == 0 {
		return nil
	}
	return s.update(nil)
}

func (s *Store) count(transfer TransferStats) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.counted == (TransferStats{}) {
		s.options.AfterFunc(totalsDelay, func() { _ = s.Flush() }) // InMemory reports the failure.
	}
	s.counted.add(transfer)
}

// update saves the counted transfers and then change, which may be nil. The
// order lets a change reset the totals. The caller holds s.mu.
func (s *Store) update(change func(*Config)) error {
	if counted := s.counted; counted != (TransferStats{}) {
		s.counted = TransferStats{}
		s.unsaved = append(s.unsaved, func(c *Config) { c.TransferStats.add(counted) })
	}
	if change != nil {
		s.unsaved = append(s.unsaved, change)
	}
	return s.save()
}

// load reads the file into s.saved. A missing file leaves s.saved as it is, and
// so does a damaged one, whose content load returns.
func (s *Store) load() (damaged []byte, err error) {
	if s.path == "" {
		return nil, errNoDir
	}
	var data []byte
	err = retryInUse(func() (err error) {
		data, err = os.ReadFile(s.path)
		return err
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var cfg Config
	if json.Unmarshal(data, &cfg) != nil {
		return data, nil
	}
	s.saved = cfg
	return nil, nil
}

// save applies the unsaved changes to the file as it is now and replaces it,
// all under the file lock. The caller holds s.mu or is the only user of s.
func (s *Store) save() error {
	defer s.lock()()
	damaged, err := s.load()
	cfg := s.saved
	var rejected error
	kept := s.unsaved[:0]
	for _, change := range s.unsaved {
		next := cfg
		change(&next)
		// Kept, such a change would block every later save.
		if _, err := json.Marshal(next); err != nil {
			rejected = fmt.Errorf("config: change dropped: %w", err)
			continue
		}
		cfg, kept = next, append(kept, change)
	}
	s.unsaved = kept
	if !deviceIDPattern.MatchString(cfg.DeviceID) {
		cfg.DeviceID = s.current.DeviceID
	}
	if !deviceIDPattern.MatchString(cfg.DeviceID) {
		cfg.DeviceID = newDeviceID()
	}
	s.current = cfg
	// A file that could not be read is not replaced: its content would be lost.
	if err == nil {
		err = s.write(cfg, damaged)
	}
	if err != nil {
		s.err = fmt.Errorf("config: %w", err)
	} else {
		s.saved, s.unsaved, s.err = cfg, nil, nil
	}
	return errors.Join(rejected, s.err)
}

// lock keeps other programs from changing the file until unlock is called. It
// goes on unlocked when the lock file cannot be opened, or when another program
// keeps the lock for lockWait.
func (s *Store) lock() (unlock func()) {
	if s.path == "" {
		return func() {}
	}
	dir := filepath.Dir(s.path)
	_ = os.MkdirAll(dir, 0o700) // write reports the failure
	file, err := os.OpenFile(filepath.Join(dir, lockName), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return func() {}
	}
	deadline := time.Now().Add(lockWait)
	for errors.Is(filelock.TryLock(file), filelock.ErrLocked) && time.Now().Before(deadline) {
		time.Sleep(lockRetry)
	}
	return func() {
		filelock.Unlock(file) // does nothing without the lock
		_ = file.Close()
	}
}

// write replaces the file with cfg, after it copied a damaged file aside.
func (s *Store) write(cfg Config, damaged []byte) error {
	data, err := json.Marshal(cfg, jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	if damaged != nil {
		if err := replaceFile(s.path+".bak", damaged); err != nil {
			return err
		}
	}
	return replaceFile(s.path, append(data, '\n'))
}

// replaceFile writes data in one step: a crash leaves the old or the new
// content.
func replaceFile(path string, data []byte) error {
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	err = errors.Join(err, f.Sync(), f.Close())
	if err == nil {
		err = retryInUse(func() error { return os.Rename(tmp, path) })
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// retryInUse runs op again for up to inUseWait while it fails because another
// program has the file open.
func retryInUse(op func() error) error {
	deadline := time.Now().Add(inUseWait)
	for {
		err := op()
		if !inUse(err) || !time.Now().Before(deadline) {
			return err
		}
		time.Sleep(inUseRetry)
	}
}

// newDeviceID returns 128 random bits in hexadecimal.
func newDeviceID() string {
	var id [16]byte
	rand.Read(id[:]) // never fails
	return hex.EncodeToString(id[:])
}
