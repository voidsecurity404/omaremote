package i18n

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Every language must have exactly the same keys.
func TestCatalogParity(t *testing.T) {
	base := set(Keys("en"))
	for lang := range catalogs {
		got := set(Keys(lang))
		for k := range base {
			if !got[k] {
				t.Errorf("%s: missing %q", lang, k)
			}
		}
		for k := range got {
			if !base[k] {
				t.Errorf("%s: extra key %q (not in en)", lang, k)
			}
		}
	}
}

var verbRe = regexp.MustCompile(`%[-+# 0]*[0-9]*(\.[0-9]+)?[vsdqfxXtgec%]`)

// Translations must use the same format verbs in the same order, or Sprintf
// would print %!s(MISSING) or swap arguments.
func TestFormatVerbs(t *testing.T) {
	for _, k := range Keys("en") {
		want := verbs(en[k])
		for lang, cat := range catalogs {
			if got := verbs(cat[k]); strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("%s %q: verbs %v, en has %v", lang, k, got, want)
			}
		}
	}
}

func verbs(s string) []string {
	var out []string
	for _, m := range verbRe.FindAllString(s, -1) {
		if m != "%%" {
			out = append(out, m[len(m)-1:])
		}
	}
	return out
}

// Telegram rejects messages with unbalanced HTML; check the tags we use.
func TestBalancedHTML(t *testing.T) {
	tags := []string{"b", "i", "code", "pre", "u", "s"}
	for lang, cat := range catalogs {
		for k, v := range cat {
			for _, tag := range tags {
				if o, c := strings.Count(v, "<"+tag+">"), strings.Count(v, "</"+tag+">"); o != c {
					t.Errorf("%s %q: <%s> opened %d, closed %d", lang, k, tag, o, c)
				}
			}
		}
	}
}

// Every literal key used by the Go code must exist in the catalog.
func TestKeysUsedInCode(t *testing.T) {
	root := filepath.Join("..")
	callRe := regexp.MustCompile(`(?:\bb\.t|\bi18n\.T\([^,()]+,|\bT\(lang,)\s*\(?\s*"([a-z_]+\.[a-z_.]+|[a-z_]+)"`)
	known := set(Keys("en"))
	var missing []string
	matched := 0
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, m := range callRe.FindAllStringSubmatch(string(b), -1) {
			matched++
			if !known[m[1]] {
				missing = append(missing, p+": "+m[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if matched < 100 {
		t.Fatalf("only %d translation calls found — the scanner regex is broken", matched)
	}
	sort.Strings(missing)
	for _, m := range missing {
		t.Errorf("unknown i18n key %s", m)
	}
}

func TestFallback(t *testing.T) {
	if got := T("xx", "no.such.key"); got != "no.such.key" {
		t.Fatalf("fallback = %q", got)
	}
	if !Supported("uz") || !Supported("ru") || !Supported("en") || Supported("de") {
		t.Fatal("Supported wrong")
	}
}

func set(keys []string) map[string]bool {
	m := make(map[string]bool, len(keys))
	for _, k := range keys {
		m[k] = true
	}
	return m
}
