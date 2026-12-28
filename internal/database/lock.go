package database

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// fileLock is an exclusive advisory lock on a file adjacent to the database.
type fileLock struct {
	file *os.File
}

// acquireLock takes a non-blocking exclusive flock. Symbolic links, non-regular
// files and hardlinked lock files are refused before SQLite can be opened.
func acquireLock(path string) (*fileLock, error) {
	lp := lockPath(path)
	f, err := os.OpenFile(lp, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidStorage, err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("%w: %v", ErrInvalidStorage, err)
	}
	if err := validateRegularFile(info); err != nil {
		f.Close()
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, ErrLockContended
		}
		return nil, fmt.Errorf("%w: %v", ErrInvalidStorage, err)
	}
	return &fileLock{file: f}, nil
}

// Release unlocks and closes the lock file. It is idempotent.
func (l *fileLock) Release() error {
	if l.file == nil {
		return nil
	}
	unlockErr := syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	closeErr := l.file.Close()
	l.file = nil
	return errors.Join(unlockErr, closeErr)
}
