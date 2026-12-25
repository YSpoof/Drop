// Package dialog shows the dialogs of the system: choosing files or a folder,
// and a message box.
//
// Files, Folder and Message have the same signatures on every system. Only
// System differs: it holds what a dialog needs there. A dialog that the user
// closes without a choice gives an empty result and no error. A dialog that its
// context ends is closed, and the error wraps the one of the context.
//
// The chosen paths are absolute. Errors never hold them, so they may be logged.
package dialog

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/ncruces/zenity"
)

// Kind is the kind of a message box.
type Kind int

// The kinds of a message box.
const (
	Information Kind = iota
	Error
)

// selectWithZenity shows the file dialog of the zenity package, which is the one
// of Windows itself there, and the one of an installed program on Linux.
func selectWithZenity(folder bool, dir string, options ...zenity.Option) ([]string, error) {
	if dir != "" {
		// With the separator the dialog opens in dir, not beside it.
		options = append(options, zenity.Filename(dir+string(filepath.Separator)))
	}
	var paths []string
	var err error
	if folder {
		var path string
		path, err = zenity.SelectFile(append(options, zenity.Directory())...)
		paths = []string{path}
	} else {
		paths, err = zenity.SelectFileMultiple(options...)
	}
	switch {
	case errors.Is(err, zenity.ErrCanceled):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("dialog: %w", err)
	}
	return absolute(paths)
}

// messageWithZenity shows the message box of the zenity package. Closing it is
// no error.
func messageWithZenity(kind Kind, message string, options ...zenity.Option) error {
	show := zenity.Info
	if kind == Error {
		show = zenity.Error
	}
	if err := show(message, options...); err != nil && !errors.Is(err, zenity.ErrCanceled) {
		return fmt.Errorf("dialog: %w", err)
	}
	return nil
}

// absolute cleans the chosen paths, which must all be absolute.
func absolute(paths []string) ([]string, error) {
	for i, path := range paths {
		if !filepath.IsAbs(path) {
			return nil, errors.New("dialog: a chosen path is not absolute")
		}
		paths[i] = filepath.Clean(path)
	}
	return paths, nil
}

// first returns the only path of a folder dialog, or "" after a cancel.
func first(paths []string, err error) (string, error) {
	if err != nil || len(paths) == 0 {
		return "", err
	}
	return paths[0], nil
}
