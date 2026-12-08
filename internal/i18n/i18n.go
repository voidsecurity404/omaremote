// Package i18n holds the bot's message catalogs (Uzbek, Russian, English).
// Messages use Telegram HTML; arguments are already escaped by callers.
package i18n

import "fmt"

// Default is the fallback language.
const Default = "uz"

var catalogs = map[string]map[string]string{"uz": uz, "ru": ru, "en": en}

// Supported reports whether lang has a catalog.
func Supported(lang string) bool { _, ok := catalogs[lang]; return ok }

// T looks up key in lang (falling back to English, then the key) and
// formats it with args.
func T(lang, key string, args ...any) string {
	s, ok := catalogs[lang][key]
	if !ok {
		if s, ok = en[key]; !ok {
			s = key
		}
	}
	if len(args) == 0 {
		return s
	}
	return fmt.Sprintf(s, args...)
}

// Keys returns every key of a catalog (for tests).
func Keys(lang string) []string {
	out := make([]string, 0, len(catalogs[lang]))
	for k := range catalogs[lang] {
		out = append(out, k)
	}
	return out
}
