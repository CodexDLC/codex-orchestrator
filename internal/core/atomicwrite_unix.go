//go:build !windows

package core

import (
	"fmt"
	"os"
	"path/filepath"
)

func replaceFile(source, target string) error {
	if err := os.Rename(source, target); err != nil {
		return fmt.Errorf("replace %q: %w", target, err)
	}
	return nil
}

func AtomicWrite(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create parent directory %q: %w", dir, err)
	}
	file, err := os.CreateTemp(dir, ".codex-orch-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary file in %q: %w", dir, err)
	}
	temporary := file.Name()
	defer os.Remove(temporary)

	if err := file.Chmod(mode); err != nil {
		file.Close()
		return fmt.Errorf("set permissions on temporary file: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return fmt.Errorf("write temporary file: %w", err)
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return fmt.Errorf("sync temporary file: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close temporary file: %w", err)
	}
	if err := replaceFile(temporary, path); err != nil {
		return err
	}
	return nil
}
