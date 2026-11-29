package config

import "golang.org/x/sys/windows"

// MoveFile publishes without replacement, including on volumes without hard links.
func publishSnapshot(src, dst string) error {
	from, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	return windows.MoveFile(from, to)
}
