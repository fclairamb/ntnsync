//go:build linux || darwin

package store

import (
	"fmt"
	"os"
	"syscall"
)

// diskUsagePercent returns how full the filesystem holding path is, the way
// df computes it: used / (used + available to unprivileged users).
func diskUsagePercent(path string) (float64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, fmt.Errorf("statfs %s: %w", path, err)
	}

	used := float64(stat.Blocks - stat.Bfree)
	total := used + float64(stat.Bavail)
	if total == 0 {
		return 0, nil
	}
	return used * 100 / total, nil
}

// sameDevice reports whether a and b live on the same filesystem.
func sameDevice(a, b string) (bool, error) {
	devA, err := deviceOf(a)
	if err != nil {
		return false, err
	}
	devB, err := deviceOf(b)
	if err != nil {
		return false, err
	}
	return devA == devB, nil
}

func deviceOf(path string) (uint64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, fmt.Errorf("stat %s: %w", path, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, errDiskUsageUnsupported
	}
	return uint64(st.Dev), nil //nolint:unconvert // Dev is int32 on darwin, uint64 on linux
}
