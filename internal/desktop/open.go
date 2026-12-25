package desktop

// Showing files, folders and links in other programs. The type opener and its
// methods open and showInFolder are of each system.

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

const (
	// openerLimit is the longest wait for the file manager or for a program
	// that opens something. Two of them take less than the 10 seconds of a job.
	openerLimit = 4 * time.Second
	// maxLink is the longest address in bytes that openLink takes.
	maxLink = 2048
)

var (
	errOutsideDownloads = errors.New("desktop: not in the download folder")
	errLink             = errors.New("desktop: not an address that Drop opens")
)

// runner starts a program that shows something, and returns how it ended.
type runner func(ctx context.Context, cmd *exec.Cmd) error

// runOpener is the runner of the app. A program that still runs after
// openerLimit can be the one that shows what was asked for, so it is left
// alone, also when ctx ends.
func runOpener(ctx context.Context, cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	select {
	case err := <-ended:
		return err
	case <-time.After(openerLimit):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// openDownloads shows the download folder dir, which it creates first when it
// is missing. It fails when dir is a file, which is never opened.
func (o opener) openDownloads(ctx context.Context, dir string) error {
	if !filepath.IsAbs(dir) {
		return errOutsideDownloads
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("desktop: download folder: %w", err)
	}
	return o.openFolder(ctx, filepath.Clean(dir))
}

// openLink opens an http, https or mailto address in the program of the user
// for it. Any other address is refused with errLink.
func (o opener) openLink(ctx context.Context, link string) error {
	if err := checkLink(link); err != nil {
		return err
	}
	return o.open(ctx, link)
}

// checkLink accepts an address of at most maxLink bytes with a host, or a
// mailto address that holds only the recipient: some mail programs attach a
// local file that the rest of such an address names.
func checkLink(link string) error {
	u, err := url.Parse(link)
	if err != nil || len(link) > maxLink || strings.ContainsFunc(link, unicode.IsSpace) {
		return errLink
	}
	switch u.Scheme {
	case "http", "https":
		if u.Host != "" {
			return nil
		}
	case "mailto":
		if u.Opaque != "" && !strings.ContainsAny(link, "?&#") {
			return nil
		}
	}
	return errLink
}

// inDownloads returns path cleaned. It must exist and be in the download folder
// downloads, also after all links are followed, and not be that folder itself:
// showing it would open the folder around it. For a missing one the error wraps
// fs.ErrNotExist.
func inDownloads(downloads, path string) (string, error) {
	if !filepath.IsAbs(downloads) || !filepath.IsAbs(path) {
		return "", errOutsideDownloads
	}
	path = filepath.Clean(path)
	root, err := finalPath(filepath.Clean(downloads))
	if err != nil {
		return "", fmt.Errorf("desktop: download folder: %w", err)
	}
	target, err := finalPath(path)
	if err != nil {
		return "", fmt.Errorf("desktop: show in folder: %w", err)
	}
	if rel, err := filepath.Rel(root, target); err != nil || rel == "." || !filepath.IsLocal(rel) {
		return "", errOutsideDownloads
	}
	return path, nil
}
