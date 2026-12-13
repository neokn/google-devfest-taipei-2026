package mcp

import "time"

// SetAuthHTTPTimeout shortens the authorization-server timeout for a test.
func SetAuthHTTPTimeout(d time.Duration) (restore func()) {
	old := authHTTPTimeout
	authHTTPTimeout = d
	return func() { authHTTPTimeout = old }
}
