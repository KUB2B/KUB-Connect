//go:build !windows && !linux

package sysproxy

// ClearStale is a no-op outside Windows and Linux.
func ClearStale() (bool, error) { return false, nil }
