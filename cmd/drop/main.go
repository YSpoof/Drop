// Command drop is the command-line client of Drop.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"golang.org/x/term"

	"drop/internal/build"
	"drop/internal/clipboard"
	"drop/internal/config"
	"drop/internal/publicip"
	"drop/internal/text"
	"drop/internal/transfer"
	"drop/internal/tui"
)

// launch is what a mode starts with.
type launch struct {
	options options
	store   *config.Store
	server  config.Server
	// downloadDir is the prepared download folder of quick mode. It is empty in
	// interactive mode, where the settings can change the folder: each session
	// resolves it from store and options.out, and prepares it before it
	// connects.
	downloadDir    string
	stdin          io.Reader
	stdout, stderr io.Writer
}

// mode runs interactive or quick mode until the program is to end, with the
// terminal restored. A nil error means exit code 0. Any other error means exit
// code 1, and its message, a sentence of internal/text, is printed after erro:.
type mode func(ctx context.Context, l launch) error

// deps is what run takes from this computer and from the rest of the program.
type deps struct {
	// isTerminal reports whether a standard stream is a terminal.
	isTerminal func(stream any) bool
	stat       func(string) (fs.FileInfo, error)
	// config is passed to config.Open. Its Getenv is required, and also reads
	// the server address.
	config             config.Options
	interactive, quick mode
}

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr,
		deps{isTerminal: isTerminal, stat: os.Stat, config: config.Options{Getenv: os.Getenv},
			interactive: withSessions(interactiveMode, publicip.Service),
			quick:       withSessions(quickMode, publicip.Service)}))
}

// withSessions is the mode that start runs with sessions over the network. See
// newSessions for ipService.
func withSessions(start func(context.Context, launch, tui.NewSession) error, ipService string) mode {
	return func(ctx context.Context, l launch) error {
		return start(ctx, l, newSessions(l, ipService))
	}
}

// interactiveMode counts the start and shows the screens.
func interactiveMode(ctx context.Context, l launch, newSession tui.NewSession) error {
	// The screens work without a saved configuration too.
	_ = l.store.Update(func(c *config.Config) { c.CLI.CountStart() })
	return tui.Run(ctx, tui.Deps{
		Config:          l.store,
		Server:          l.server,
		Copy:            clipboard.Copy,
		NewSession:      newSession,
		ProtocolVersion: transfer.ProtocolVersion,
		Start: tui.Start{
			Host:        l.options.host,
			Code:        l.options.code,
			DownloadDir: l.options.out,
			Files:       l.options.files,
			Folders:     l.options.folders,
		},
		Input:  l.stdin,
		Output: l.stdout,
	})
}

func isTerminal(stream any) bool {
	file, ok := stream.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}

// run is the whole program behind main. It returns the exit code.
func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, d deps) int {
	fail := func(message string) int {
		fmt.Fprintln(stderr, text.ErrorLine(text.Clean(message)))
		return 1
	}

	opts, err := parseArgs(args, d.stat)
	if err != nil {
		argErr := err.(*argError)
		code := fail(argumentMessage(argErr))
		if argErr.showUsage() {
			fmt.Fprintln(stderr, text.Usage)
		}
		return code
	}
	if opts.help {
		fmt.Fprintln(stdout, text.Usage)
		return 0
	}
	if opts.version {
		fmt.Fprintln(stdout, text.Version(build.Version), text.ClientRelease(build.ClientVersion))
		return 0
	}

	server, err := config.ParseServer(d.config.Getenv)
	if err != nil {
		return fail(text.ErrServerURL(d.config.Getenv("DROP_WS_URL")))
	}
	start := d.quick
	if !opts.quick {
		if !d.isTerminal(stdin) || !d.isTerminal(stdout) {
			return fail(text.ErrNotATerminal)
		}
		start = d.interactive
	}

	store := config.Open(d.config)
	// A configuration that cannot be written does not change the exit code.
	defer func() { _ = store.Flush() }()

	l := launch{options: opts, store: store, server: server, stdin: stdin, stdout: stdout, stderr: stderr}
	if opts.quick {
		if l.downloadDir, err = store.DownloadDir(opts.out); err != nil {
			return fail(text.ErrNoDownloadDir)
		}
		if err := config.PrepareDownloadDir(l.downloadDir); err != nil {
			return fail(text.ErrDownloadDir(l.downloadDir, text.ErrorDetail(err)))
		}
	}
	if err := start(ctx, l); err != nil {
		return fail(err.Error())
	}
	return 0
}

// argumentMessage is the sentence for the rule that the arguments break.
func argumentMessage(e *argError) string {
	switch e.rule {
	case ruleUnknownFlag:
		return text.ErrArgument(e.value)
	case ruleRepeatedFlag:
		return text.ErrRepeatedFlag(e.value)
	case ruleMissingValue:
		return text.ErrMissingValue(e.value)
	case ruleHostAndCode:
		return text.ErrHostAndCode
	case ruleQuickWithoutRole:
		return text.ErrQuickNeedRole
	case ruleInvalidCode:
		return text.ErrInvalidCode
	case ruleMissingPath:
		if errors.Is(e.err, fs.ErrNotExist) {
			return text.ErrPathMissing(e.value)
		}
		return text.ErrPathAccess(e.value, text.ErrorDetail(e.err))
	default: // ruleUnsupportedPath
		return text.ErrPathKind(e.value)
	}
}
