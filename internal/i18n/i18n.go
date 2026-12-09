// Package i18n holds the bot's message catalogs (Uzbek, Russian, English).
// Messages use Telegram HTML; arguments are already escaped by callers.
package i18n

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// Default is the fallback language.
const Default = "uz"

// Auto is the language setting that follows the admin's Telegram app (and,
// until the bot has heard from them, the computer's language).
const Auto = "auto"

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

// Match maps a language tag ("ru", "ru-RU", "uz_UZ.UTF-8") to a catalog, or
// "" when there is none for it.
func Match(tag string) string {
	tag = strings.ToLower(strings.TrimSpace(tag))
	if i := strings.IndexAny(tag, "-_.@"); i >= 0 {
		tag = tag[:i]
	}
	if Supported(tag) {
		return tag
	}
	return ""
}

// System is the computer's language from the locale environment, or "".
func System() string {
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(k); v != "" {
			return Match(v)
		}
	}
	return ""
}

// Resolve picks the language to speak: the setting itself unless it is auto,
// then the admin's Telegram language, then the computer's, then English.
func Resolve(setting, telegram string) string {
	if Supported(setting) {
		return setting
	}
	if l := Match(telegram); l != "" {
		return l
	}
	if l := System(); l != "" {
		return l
	}
	return "en"
}

// Error is an error the user reads. Error() gives English for logs; Message
// gives the user's language.
type Error struct {
	Key  string
	Args []any
}

// Err makes an Error from a catalog key ("err.…") and its arguments.
func Err(key string, args ...any) *Error { return &Error{Key: key, Args: args} }

func (e *Error) Error() string { return T("en", e.Key, e.Args...) }

// Message returns err's text in lang when it is (or wraps) an Error, and
// err.Error() otherwise.
func Message(lang string, err error) string {
	var e *Error
	if errors.As(err, &e) {
		return T(lang, e.Key, e.Args...)
	}
	return err.Error()
}

// Keys returns every key of a catalog (for tests).
func Keys(lang string) []string {
	out := make([]string, 0, len(catalogs[lang]))
	for k := range catalogs[lang] {
		out = append(out, k)
	}
	return out
}
