//go:build !windows

package relay

// No key store is assumed outside Windows: relays.json is readable by its owner only.
func protect(b []byte) ([]byte, error)   { return b, nil }
func unprotect(b []byte) ([]byte, error) { return b, nil }
