//go:build !darwin && !windows

package mcp

// DefaultSessionStore keeps sessions in memory: on Linux and other systems
// goost does not use a credential store yet, so every start signs in again.
func DefaultSessionStore() SessionStore { return &MemoryStore{} }

// DefaultStoreName describes DefaultSessionStore for notices.
const DefaultStoreName = "memory only"
