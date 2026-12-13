package mcp

import "testing"

func TestCheckAuthURL(t *testing.T) {
	for u, ok := range map[string]bool{
		"https://auth.example/authorize":   true,
		"http://127.0.0.1:9/authorize":     true,
		"http://localhost:9/authorize":     true,
		"http://[::1]:9/authorize":         true,
		"http://auth.example/authorize":    false,
		"file:///etc/passwd":               false,
		"javascript:alert(1)":              false,
		"x-custom-handler://open?cmd=calc": false,
	} {
		if err := checkAuthURL(u); (err == nil) != ok {
			t.Errorf("checkAuthURL(%q) = %v, want ok=%v", u, err, ok)
		}
	}
}
