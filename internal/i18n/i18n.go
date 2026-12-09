// Package i18n holds the message catalogs (Russian and English). The admin
// picks the language; it is never guessed after installation.
// Messages use Telegram HTML; arguments are already escaped by callers.
package i18n

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

var catalogs = map[string]map[string]string{"ru": ru, "en": en}

// Languages lists the supported languages in picker order.
var Languages = []string{"ru", "en"}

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

// Match maps a language tag ("ru", "ru-RU", "en_US.UTF-8") to a catalog, or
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

// Default is the language a fresh installation starts with, until the
// admin picks one: Russian on a Russian system, English otherwise.
func Default() string {
	if System() == "ru" {
		return "ru"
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
