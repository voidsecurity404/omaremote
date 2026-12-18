package alerts

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTrimKeepsUTF8(t *testing.T) {
	s := strings.Repeat("Уведомление ", 20)
	for n := 1; n < len(s); n += 3 {
		if got := trim(s, n); !utf8.ValidString(got) {
			t.Fatalf("trim(_, %d) = %q is not valid UTF-8", n, got)
		}
	}
	if got := trim("bad \xff text", 100); !utf8.ValidString(got) {
		t.Fatalf("invalid input not cleaned: %q", got)
	}
}

func TestEscAndStripTags(t *testing.T) {
	if got := esc(`<b>"a" & b</b>`); strings.ContainsAny(got, "<>") {
		t.Fatalf("esc left tags: %q", got)
	}
	if got := stripTags("<b>hi</b> there"); got != "hi there" {
		t.Fatalf("stripTags = %q", got)
	}
}
