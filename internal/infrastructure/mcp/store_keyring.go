//go:build darwin || windows

package mcp

import (
	"errors"

	"github.com/zalando/go-keyring"
)

// DefaultSessionStore returns the OS credential store: the macOS Keychain or
// the Windows Credential Manager.
func DefaultSessionStore() SessionStore { return chunkedStore{backend: osKeyring{}} }

// DefaultStoreName describes DefaultSessionStore for notices.
const DefaultStoreName = "the system keychain"

type osKeyring struct{}

func (osKeyring) Get(service, user string) (string, error) {
	v, err := keyring.Get(service, user)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", errSecretNotFound
	}
	return v, err
}

func (osKeyring) Set(service, user, secret string) error { return keyring.Set(service, user, secret) }

func (osKeyring) Delete(service, user string) error { return keyring.Delete(service, user) }
