package service

import "testing"

// A port as written becomes the address to listen on.
func TestAddress(t *testing.T) {
	for in, want := range map[string]string{"": ":1111", "1111": ":1111", ":8080": ":8080", "127.0.0.1:9000": "127.0.0.1:9000"} {
		if got, err := Address(in); err != nil || got != want {
			t.Errorf("Address(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"0", "70000", "http", ":"} {
		if _, err := Address(bad); err == nil {
			t.Errorf("Address(%q) passed", bad)
		}
	}
}
