package apply

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrBusy means another apply or undo is running, in this process or another.
var ErrBusy = errors.New("another apply or undo is already running")

// lockRuns takes an exclusive OS lock on the runs folder. The OS releases it
// if the process dies, so a crash never leaves a stale lock.
func lockRuns(runsDir string) (func(), error) {
	if err := os.MkdirAll(runsDir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(runsDir, ".lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		f.Close()
		if errors.Is(err, errWouldBlock) {
			return nil, ErrBusy
		}
		return nil, fmt.Errorf("locking %s: %w", runsDir, err)
	}
	return func() {
		_ = unlockFile(f)
		f.Close()
	}, nil
}

var errWouldBlock = errors.New("would block")
