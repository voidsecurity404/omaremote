package i18n

import (
	"errors"
	"fmt"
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
	callRe := regexp.MustCompile(`(?:\bb\.t|\bs\.t|\bi18n\.Err|\bi18n\.T\([^,()]+,|\bT\(lang,)\s*\(?\s*"([a-z_]+\.[a-z_.]+|[a-z_]+)"`)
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
	if Supported("uz") || !Supported("ru") || !Supported("en") || Supported("de") || Supported("auto") {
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

func TestMatchAndDefault(t *testing.T) {
	for in, want := range map[string]string{
		"ru": "ru", "ru-RU": "ru", "en-GB": "en", "EN": "en", "en_US.UTF-8": "en",
		"uz": "", "uz_UZ.UTF-8": "", "de": "", "": "", "C.UTF-8": "",
	} {
		if got := Match(in); got != want {
			t.Errorf("Match(%q) = %q, want %q", in, got, want)
		}
	}
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	for locale, want := range map[string]string{"ru_RU.UTF-8": "ru", "en_US.UTF-8": "en", "uz_UZ.UTF-8": "en", "de_DE.UTF-8": "en", "C": "en", "": "en"} {
		t.Setenv("LANG", locale)
		if got := Default(); got != want {
			t.Errorf("Default() with LANG=%q = %q, want %q", locale, got, want)
		}
	}
}

func TestError(t *testing.T) {
	err := fmt.Errorf("upload: %w", Err("err.file_large", 50))
	if got := Message("ru", err); !strings.Contains(got, "50") || Match("ru") != "ru" || got == err.Error() {
		t.Fatalf("Message(ru) = %q", got)
	}
	if got := Err("err.file_large", 50).Error(); got != T("en", "err.file_large", 50) {
		t.Fatalf("Error() = %q, want English", got)
	}
	if got := Message("en", errors.New("disk full")); got != "disk full" {
		t.Fatalf("plain error = %q", got)
	}
}
