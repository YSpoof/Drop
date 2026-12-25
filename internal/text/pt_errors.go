package text

import (
	"errors"
	"io/fs"
	"os"
)

// ErrorDetail is the cause of a failed file operation, for the errors with a
// detail. Apart from a refused permission, it is in the words of the operating
// system, without the paths of a file system error.
func ErrorDetail(err error) string {
	if errors.Is(err, fs.ErrPermission) {
		return DetailPermission
	}
	if pathErr, ok := errors.AsType[*fs.PathError](err); ok {
		return pathErr.Err.Error()
	}
	if linkErr, ok := errors.AsType[*os.LinkError](err); ok {
		return linkErr.Err.Error()
	}
	return err.Error()
}
