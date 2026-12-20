package main

import (
	"testing"
	"time"

	"tufpub/internal/tuf"
)

func TestExpiryNote(t *testing.T) {
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		left  time.Duration
		days  int
		level int
	}{
		{7 * 24 * time.Hour, 7, 0},    // freshly signed: fine
		{36 * time.Hour, 7, 0},        // more than a fifth of a week left
		{30 * time.Hour, 7, 1},        // less than a fifth
		{40 * 24 * time.Hour, 180, 0}, // 36 days is the fifth of 180
		{30 * 24 * time.Hour, 180, 1},
		{-time.Minute, 7, 2},
	} {
		_, level := expiryNote(tuf.RoleStatus{Role: tuf.Timestamp, Expires: now.Add(c.left)}, c.days, now)
		if level != c.level {
			t.Errorf("left %v of %d days: level %d, want %d", c.left, c.days, level, c.level)
		}
	}
}

func TestStateLists(t *testing.T) {
	s := uiState{paths: []string{"a/x/changelog.xml", "a/x/x-1.0.0.zip", "a/x/x-1.0.1.zip", "b/y/y-2.0.0.zip", "b/y/updates.xml"}}
	if got := s.archives(); len(got) != 3 {
		t.Errorf("archives: %v", got)
	}
	if got := s.extensions(); len(got) != 2 || got[0] != "a/x" || got[1] != "b/y" {
		t.Errorf("extensions: %v", got)
	}
}
