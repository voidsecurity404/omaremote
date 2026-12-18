package web

import (
	"slices"
	"testing"
)

func TestWithUTF8Locale(t *testing.T) {
	got := withUTF8Locale([]string{"PATH=/usr/bin", "LC_ALL=C", "LANG=C"})
	if !slices.Contains(got, "LC_ALL=C.UTF-8") || slices.Contains(got, "LC_ALL=C") || !slices.Contains(got, "PATH=/usr/bin") {
		t.Fatalf("withUTF8Locale = %v", got)
	}
}
