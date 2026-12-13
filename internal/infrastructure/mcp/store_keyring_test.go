//go:build darwin || windows

package mcp

import (
	"fmt"
	"os"
	"testing"
	"time"
)

// TestOSKeyringRoundTrip uses the real credential store with a unique key and
// removes it afterwards. It skips when the store is unavailable (for example
// a locked keychain in CI).
func TestOSKeyringRoundTrip(t *testing.T) {
	st := chunkedStore{backend: osKeyring{}}
	key := fmt.Sprintf("goost-test://%d-%d/mcp", os.Getpid(), time.Now().UnixNano())
	t.Cleanup(func() { st.delete(key) })
	if err := st.Save(key, bigSession(6000)); err != nil {
		t.Skipf("system credential store unavailable: %v", err)
	}
	got, err := st.Load(key)
	if err != nil || got == nil || len(got.Token.AccessToken) != 6000 {
		t.Fatalf("round trip: %v %v", got, err)
	}
}
