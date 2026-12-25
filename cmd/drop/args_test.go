package main

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

// disk holds the files a.txt, b.txt and -notes.txt, the folder photos and the
// named pipe pipe.
var disk = fstest.MapFS{
	"a.txt":      {},
	"b.txt":      {},
	"-notes.txt": {},
	"photos":     {Mode: fs.ModeDir},
	"pipe":       {Mode: fs.ModeNamedPipe},
}

func stat(name string) (fs.FileInfo, error) { return disk.Stat(path.Clean(name)) }

func line(s string) []string { return strings.Fields(s) }

// The cases named "scenario" cover "Launch arguments" and "Argument
// validation".
func TestParseArgs(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want options
	}{
		{"no arguments", nil, options{}},
		{"scenario Flags after paths", line("--quick --host ./a.txt --out /tmp/out"),
			options{quick: true, host: true, out: "/tmp/out", files: []string{"./a.txt"}}},
		{"flags before and between paths", line("b.txt --code 4821 a.txt --quick"),
			options{quick: true, code: "4821", files: []string{"b.txt", "a.txt"}}},
		{"files and folders", line("--host a.txt photos b.txt"),
			options{host: true, files: []string{"a.txt", "b.txt"}, folders: []string{"photos"}}},
		{"values after =", line("--code=0624 --out=/tmp/a=b"), options{code: "0624", out: "/tmp/a=b"}},
		{"value with a dash after =", line("--out=-x"), options{out: "-x"}},
		{"scenario Path that starts with a dash", line("--quick --host -- -notes.txt"),
			options{quick: true, host: true, files: []string{"-notes.txt"}}},
		{"everything after -- is a path", line("-- a.txt -notes.txt"),
			options{files: []string{"a.txt", "-notes.txt"}}},
		{"nothing after --", line("--host --"), options{host: true}},
		{"scenario Code with a leading zero", line("--code 0042"), options{code: "0042"}},
		{"paths without a role", line("a.txt"), options{files: []string{"a.txt"}}},
		{"help", line("--help"), options{help: true}},
		{"help skips the other checks", line("--quick missing.txt --help -x"), options{help: true}},
		{"version", line("--version"), options{version: true}},
		{"version skips the other checks", line("--host --code 1 --version"), options{version: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseArgs(tt.args, stat)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("parseArgs(%q) = %+v, want %+v", tt.args, got, tt.want)
			}
		})
	}
}

func TestParseArgsErrors(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		rule  argRule
		value string
		usage bool
	}{
		{"scenario Single-dash flag", line("-host"), ruleUnknownFlag, "-host", true},
		{"short flag", line("-q --host"), ruleUnknownFlag, "-q", true},
		{"unknown flag", line("--url wss://x"), ruleUnknownFlag, "--url", true},
		{"unknown flag with a value", line("--url=x"), ruleUnknownFlag, "--url=x", true},
		{"value on a switch", line("--quick=true --host"), ruleUnknownFlag, "--quick=true", true},
		{"value on --help", line("--help=x"), ruleUnknownFlag, "--help=x", true},
		{"lone dash", line("-"), ruleUnknownFlag, "-", true},
		{"unknown flag before --help", line("-x --help"), ruleUnknownFlag, "-x", true},
		{"repeated switch", line("--host --host"), ruleRepeatedFlag, "--host", true},
		{"repeated value", line("--code 1111 --code=2222"), ruleRepeatedFlag, "--code", true},
		{"--code last", line("--code"), ruleMissingValue, "--code", true},
		{"--out last", line("--host --out"), ruleMissingValue, "--out", true},
		{"flag instead of a value", line("--out --quick"), ruleMissingValue, "--out", true},
		{"-- instead of a value", line("--code -- 1234"), ruleMissingValue, "--code", true},
		{"empty folder after =", line("--out="), ruleMissingValue, "--out", true},
		{"empty folder", []string{"--out", ""}, ruleMissingValue, "--out", true},
		{"host and code", line("--host --code 1234"), ruleHostAndCode, "", true},
		{"scenario Quick mode without a role", line("--quick ./a.txt"), ruleQuickWithoutRole, "", true},
		{"short code", line("--code 123"), ruleInvalidCode, "123", false},
		{"long code", line("--code 12345"), ruleInvalidCode, "12345", false},
		{"letters in the code", line("--quick --code 12a4"), ruleInvalidCode, "12a4", false},
		{"other digits in the code", line("--code ١٢٣٤"), ruleInvalidCode, "١٢٣٤", false},
		{"empty code", line("--code="), ruleInvalidCode, "", false},
		{"scenario Missing path", line("--quick --host ./missing.txt"), ruleMissingPath, "./missing.txt", false},
		{"neither file nor folder", line("--host a.txt pipe"), ruleUnsupportedPath, "pipe", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts, err := parseArgs(tt.args, stat)
			argErr, ok := errors.AsType[*argError](err)
			if !ok {
				t.Fatalf("parseArgs(%q) = %+v, %v, want an *argError", tt.args, opts, err)
			}
			if argErr.rule != tt.rule || argErr.value != tt.value {
				t.Errorf("rule, value = %d, %q, want %d, %q", argErr.rule, argErr.value, tt.rule, tt.value)
			}
			if argErr.showUsage() != tt.usage {
				t.Errorf("showUsage = %v, want %v", argErr.showUsage(), tt.usage)
			}
		})
	}
}

// The reason a path cannot be read reaches the caller, also with the real stat.
func TestParseArgsOnDisk(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	opts, err := parseArgs([]string{file, dir}, os.Stat)
	if err != nil {
		t.Fatal(err)
	}
	want := options{files: []string{file}, folders: []string{dir}}
	if !reflect.DeepEqual(opts, want) {
		t.Errorf("parseArgs = %+v, want %+v", opts, want)
	}
	_, err = parseArgs([]string{filepath.Join(dir, "missing")}, os.Stat)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("parseArgs = %v, want fs.ErrNotExist", err)
	}
}
