// Package filelock locks an open file against other programs. The system
// releases a lock when the process that holds it ends.
package filelock

import "errors"

// ErrLocked means that another open file holds the lock.
var ErrLocked = errors.New("filelock: locked by another program")
