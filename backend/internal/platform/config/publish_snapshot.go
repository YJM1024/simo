//go:build !windows

package config

import "os"

// Link creates the destination atomically and never overwrites a concurrent winner.
func publishSnapshot(src, dst string) error { return os.Link(src, dst) }
