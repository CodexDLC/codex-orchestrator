//go:build !windows

package install

func windowsSystemDirectory() (string, error) { return "", nil }
