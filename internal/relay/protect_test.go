package relay

import (
	"bytes"
	"runtime"
	"testing"
)

func TestProtectRoundTrip(t *testing.T) {
	secret := []byte("private key bytes")
	p, err := protect(secret)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" && bytes.Contains(p, secret) {
		t.Error("stored in the clear")
	}
	if got, err := unprotect(p); err != nil || !bytes.Equal(got, secret) {
		t.Errorf("unprotect = %q, %v", got, err)
	}
}
