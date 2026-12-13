package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/oauth2"
)

// Session is what goost keeps per OAuth-protected server between runs: the
// client it registered and the token it received. ClientSecret is set only
// when dynamic client registration issued one.
type Session struct {
	ClientID     string           `json:"client_id"`
	ClientSecret string           `json:"client_secret,omitempty"`
	AuthURL      string           `json:"auth_url"`
	TokenURL     string           `json:"token_url"`
	AuthStyle    oauth2.AuthStyle `json:"auth_style"`
	Scopes       []string         `json:"scopes,omitempty"`
	Token        *oauth2.Token    `json:"token"`
	// Origin records the .mcp.json oauth settings the session came from.
	Origin string `json:"origin"`
}

func (s *Session) config() *oauth2.Config {
	return &oauth2.Config{
		ClientID:     s.ClientID,
		ClientSecret: s.ClientSecret,
		Endpoint:     oauth2.Endpoint{AuthURL: s.AuthURL, TokenURL: s.TokenURL, AuthStyle: s.AuthStyle},
		Scopes:       s.Scopes,
	}
}

func newSession(cfg *oauth2.Config, tok *oauth2.Token) *Session {
	return &Session{
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		AuthURL:      cfg.Endpoint.AuthURL,
		TokenURL:     cfg.Endpoint.TokenURL,
		AuthStyle:    cfg.Endpoint.AuthStyle,
		Scopes:       cfg.Scopes,
		Token:        tok,
	}
}

// SessionStore persists Sessions keyed by server URL. Load returns nil, nil
// when nothing is stored.
type SessionStore interface {
	Load(key string) (*Session, error)
	Save(key string, s *Session) error
}

// MemoryStore keeps sessions for the life of the process only.
type MemoryStore struct {
	mu sync.Mutex
	m  map[string]*Session
}

// Load implements SessionStore.
func (m *MemoryStore) Load(key string) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.m[key], nil
}

// Save implements SessionStore.
func (m *MemoryStore) Save(key string, s *Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.m == nil {
		m.m = map[string]*Session{}
	}
	m.m[key] = s
	return nil
}

// secretBackend is the minimal key-value secret API a credential store offers.
type secretBackend interface {
	Get(service, user string) (string, error)
	Set(service, user, secret string) error
	Delete(service, user string) error
}

// errSecretNotFound is what a secretBackend returns for a missing item.
var errSecretNotFound = errors.New("secret not found")

// chunkSize keeps every item under the smallest backend limit: Windows
// Credential Manager stores at most 2560 bytes, and the macOS security tool
// takes at most 4096 bytes per command after base64 encoding.
const chunkSize = 1800

const keyringService = "goost-mcp-oauth"

// chunkedStore splits each session into chunks: the item named key holds the
// chunk count, and key#0, key#1, ... hold the JSON.
type chunkedStore struct {
	backend secretBackend
}

func (c chunkedStore) Load(key string) (*Session, error) {
	head, err := c.backend.Get(keyringService, key)
	if errors.Is(err, errSecretNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	n, err := strconv.Atoi(strings.TrimPrefix(head, "chunks:"))
	if err != nil || !strings.HasPrefix(head, "chunks:") {
		return nil, fmt.Errorf("stored session for %s is corrupt", key)
	}
	var b strings.Builder
	for i := range n {
		part, err := c.backend.Get(keyringService, key+"#"+strconv.Itoa(i))
		if err != nil {
			return nil, fmt.Errorf("stored session for %s: chunk %d: %w", key, i, err)
		}
		b.WriteString(part)
	}
	var s Session
	if err := json.Unmarshal([]byte(b.String()), &s); err != nil {
		return nil, fmt.Errorf("stored session for %s: %w", key, err)
	}
	return &s, nil
}

func (c chunkedStore) Save(key string, s *Session) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	old := 0
	if head, err := c.backend.Get(keyringService, key); err == nil {
		old, _ = strconv.Atoi(strings.TrimPrefix(head, "chunks:"))
	}
	n := 0
	for start := 0; start < len(data); start += chunkSize {
		end := min(start+chunkSize, len(data))
		if err := c.backend.Set(keyringService, key+"#"+strconv.Itoa(n), string(data[start:end])); err != nil {
			return err
		}
		n++
	}
	if err := c.backend.Set(keyringService, key, "chunks:"+strconv.Itoa(n)); err != nil {
		return err
	}
	for i := n; i < old; i++ {
		_ = c.backend.Delete(keyringService, key+"#"+strconv.Itoa(i))
	}
	return nil
}

func (c chunkedStore) delete(key string) {
	if head, err := c.backend.Get(keyringService, key); err == nil {
		n, _ := strconv.Atoi(strings.TrimPrefix(head, "chunks:"))
		for i := range n {
			_ = c.backend.Delete(keyringService, key+"#"+strconv.Itoa(i))
		}
	}
	_ = c.backend.Delete(keyringService, key)
}
