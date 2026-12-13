package mcp

import (
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

// fakeBackend enforces the Windows per-item limit, the tightest real one.
type fakeBackend struct{ m map[string]string }

func (f *fakeBackend) Get(service, user string) (string, error) {
	v, ok := f.m[service+"/"+user]
	if !ok {
		return "", errSecretNotFound
	}
	return v, nil
}

func (f *fakeBackend) Set(service, user, secret string) error {
	if len(secret) > 2560 {
		panic("item over the Windows Credential Manager limit")
	}
	f.m[service+"/"+user] = secret
	return nil
}

func (f *fakeBackend) Delete(service, user string) error {
	delete(f.m, service+"/"+user)
	return nil
}

func bigSession(size int) *Session {
	return &Session{
		ClientID: "c", TokenURL: "https://auth.test/token", Scopes: []string{"a", "b"},
		Token: &oauth2.Token{AccessToken: strings.Repeat("x", size), RefreshToken: "rt", Expiry: time.Unix(2000000000, 0)},
	}
}

func TestChunkedStoreRoundTripAndShrink(t *testing.T) {
	be := &fakeBackend{m: map[string]string{}}
	st := chunkedStore{backend: be}
	if s, err := st.Load("https://srv/mcp"); s != nil || err != nil {
		t.Fatalf("empty store: %v %v", s, err)
	}
	if err := st.Save("https://srv/mcp", bigSession(6000)); err != nil {
		t.Fatal(err)
	}
	big := len(be.m)
	got, err := st.Load("https://srv/mcp")
	if err != nil || got.Token.AccessToken != strings.Repeat("x", 6000) || got.Token.RefreshToken != "rt" || !got.Token.Expiry.Equal(time.Unix(2000000000, 0)) {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	// A smaller session must not leave stale chunks behind.
	if err := st.Save("https://srv/mcp", bigSession(10)); err != nil {
		t.Fatal(err)
	}
	if len(be.m) >= big || len(be.m) != 2 {
		t.Fatalf("items after shrink = %d (was %d), want header + 1 chunk", len(be.m), big)
	}
	if got, _ := st.Load("https://srv/mcp"); got.Token.AccessToken != strings.Repeat("x", 10) {
		t.Fatalf("after shrink: %q", got.Token.AccessToken)
	}
}
