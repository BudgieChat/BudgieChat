package message

import "testing"

func TestCanonicalUUID(t *testing.T) {
	tests := map[string]string{
		"0B6E2F3A-1C2D-4E5F-8A9B-0C1D2E3F4A5B": "0b6e2f3a-1c2d-4e5f-8a9b-0c1d2e3f4a5b",
		"0b6e2f3a1c2d4e5f8a9b0c1d2e3f4a5b":     "0b6e2f3a-1c2d-4e5f-8a9b-0c1d2e3f4a5b",
		"0b6e2f3a_1c2d-4e5f-8a9b-0c1d2e3f4a5b": "",
		"not a uuid":                           "",
		"0b6e2f3a-1c2d-4e5f-8a9b-0c1d2e3f4a5":  "",
		"zb6e2f3a-1c2d-4e5f-8a9b-0c1d2e3f4a5b": "",
	}
	for in, want := range tests {
		got, ok := canonicalUUID(in)
		if got != want || ok != (want != "") {
			t.Errorf("canonicalUUID(%q) = %q %v, want %q", in, got, ok, want)
		}
	}
}
