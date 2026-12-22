//go:build !(linux || darwin)

package store

// diskUsagePercent is not implemented on this platform: compaction is skipped.
func diskUsagePercent(_ string) (float64, error) {
	return 0, errDiskUsageUnsupported
}

// sameDevice is not implemented on this platform.
func sameDevice(_, _ string) (bool, error) {
	return false, errDiskUsageUnsupported
}
