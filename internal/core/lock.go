package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
)

// Lock acquires an exclusive cross-process lock until its returned release function is called.
func Lock(path string, timeout time.Duration) (func(), error) {
	if timeout <= 0 {
		return nil, fmt.Errorf("lock timeout must be positive")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create lock directory: %w", err)
	}

	// Some platforms allow flock on a directory. This path must be a file.
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		return nil, fmt.Errorf("lock path %q is a directory", path)
	} else if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("stat lock path %q: %w", path, err)
	}
	lock := flock.New(path)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	locked, err := lock.TryLockContext(ctx, 10*time.Millisecond)
	if err != nil {
		return nil, fmt.Errorf("acquire lock %q: %w", path, err)
	}
	if !locked {
		return nil, fmt.Errorf("timed out acquiring lock %q after %s", path, timeout)
	}
	return func() {
		_ = lock.Unlock()
	}, nil
}
