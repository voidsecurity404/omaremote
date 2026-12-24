package web

import (
	"testing"
	"unicode/utf8"
)

func TestTrimKeepsWholeLetters(t *testing.T) {
	for n := 1; n < 12; n++ {
		if s := trim("Привет, мир", n); !utf8.ValidString(s) || len(s) > n {
			t.Errorf("trim(%d) = %q", n, s)
		}
	}
}
