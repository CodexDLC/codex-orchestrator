//go:build windows

package install

import "golang.org/x/sys/windows"

func windowsSystemDirectory() (string, error) { return windows.GetSystemDirectory() }
