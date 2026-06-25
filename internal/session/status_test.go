package session

import "testing"

func TestParseStatusValid(t *testing.T) {
	for _, s := range []string{"working", "idle", "waiting"} {
		got, ok := ParseStatus(s)
		if !ok || string(got) != s {
			t.Errorf("ParseStatus(%q) = (%q, %v), want (%q, true)", s, got, ok, s)
		}
	}
}

func TestParseStatusInvalid(t *testing.T) {
	for _, s := range []string{"", "bogus", "Active", "PreToolUse", "active", "ended"} {
		if got, ok := ParseStatus(s); ok || got != "" {
			t.Errorf("ParseStatus(%q) = (%q, %v), want (\"\", false)", s, got, ok)
		}
	}
}
