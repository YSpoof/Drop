// The flag package is not used: it accepts -host for --host and stops at the
// first path.
package main

import (
	"fmt"
	"io/fs"
	"strings"

	"drop/internal/signaling"
)

// options are the arguments of one run.
type options struct {
	help, version bool
	quick, host   bool
	// code is the code to join, or "".
	code string
	// out replaces the download folder for this run, or is "".
	out string
	// files and folders are the paths to send, each in the order given.
	files, folders []string
}

// argRule is a rule that the arguments can break.
type argRule int

// The rules up to ruleQuickWithoutRole are about the form of the command line,
// the ones after it about its values.
const (
	// ruleUnknownFlag: the value is the whole argument.
	ruleUnknownFlag argRule = iota + 1
	// ruleRepeatedFlag: the value is the flag.
	ruleRepeatedFlag
	// ruleMissingValue: the value is the flag.
	ruleMissingValue
	ruleHostAndCode
	ruleQuickWithoutRole
	// ruleInvalidCode: the value is the code.
	ruleInvalidCode
	// ruleMissingPath: the value is the path, and err says why it cannot be
	// read.
	ruleMissingPath
	// ruleUnsupportedPath: the value is the path, which is neither a regular
	// file nor a folder.
	ruleUnsupportedPath
)

// argError is the first rule the arguments break.
type argError struct {
	rule  argRule
	value string
	err   error
}

func (e *argError) Error() string {
	return fmt.Sprintf("invalid arguments: rule %d, value %q", e.rule, e.value)
}

func (e *argError) Unwrap() error { return e.err }

// showUsage reports whether the usage text helps with this error.
func (e *argError) showUsage() bool { return e.rule <= ruleQuickWithoutRole }

// parseArgs reads the arguments that follow the program name. stat tells files
// from folders. --help and --version end the parsing: what follows them is not
// read and nothing else is checked. An error is always an *argError.
func parseArgs(args []string, stat func(string) (fs.FileInfo, error)) (options, error) {
	var opts options
	var paths []string
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			paths = append(paths, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") {
			paths = append(paths, arg)
			continue
		}
		switch arg {
		case "--help":
			return options{help: true}, nil
		case "--version":
			return options{version: true}, nil
		}

		name, value, inline := strings.Cut(arg, "=")
		var on *bool
		var target *string
		switch name {
		case "--quick":
			on = &opts.quick
		case "--host":
			on = &opts.host
		case "--code":
			target = &opts.code
		case "--out":
			target = &opts.out
		}
		if target == nil && (on == nil || inline) {
			return options{}, &argError{rule: ruleUnknownFlag, value: arg}
		}
		if seen[name] {
			return options{}, &argError{rule: ruleRepeatedFlag, value: name}
		}
		seen[name] = true
		if on != nil {
			*on = true
			continue
		}
		if !inline {
			if i+1 == len(args) || strings.HasPrefix(args[i+1], "-") {
				return options{}, &argError{rule: ruleMissingValue, value: name}
			}
			i++
			value = args[i]
		}
		*target = value
	}

	switch {
	case opts.host && seen["--code"]:
		return options{}, &argError{rule: ruleHostAndCode}
	case opts.quick && !opts.host && !seen["--code"]:
		return options{}, &argError{rule: ruleQuickWithoutRole}
	case seen["--code"] && !signaling.ValidCode(opts.code):
		return options{}, &argError{rule: ruleInvalidCode, value: opts.code}
	case seen["--out"] && opts.out == "":
		return options{}, &argError{rule: ruleMissingValue, value: "--out"}
	}

	for _, path := range paths {
		info, err := stat(path)
		switch {
		case err != nil:
			return options{}, &argError{rule: ruleMissingPath, value: path, err: err}
		case info.IsDir():
			opts.folders = append(opts.folders, path)
		case info.Mode().IsRegular():
			opts.files = append(opts.files, path)
		default:
			return options{}, &argError{rule: ruleUnsupportedPath, value: path}
		}
	}
	return opts, nil
}
