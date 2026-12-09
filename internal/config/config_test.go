package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestValidToken(t *testing.T) {
	good := []string{"123456789:AAH-abcdefghijklmnopqrstuvwxyz0123456", "12345:" + "a_b-c" + "0123456789012345678901234567"}
	bad := []string{"", "abc", "123456789", "123:short", "123456789:has space in it 0123456789012345", "123456789:AAH/abcdefghijklmnopqrstuvwxyz0123456"}
	for _, s := range good {
		if !ValidToken(s) {
			t.Errorf("ValidToken(%q) = false", s)
		}
	}
	for _, s := range bad {
		if ValidToken(s) {
			t.Errorf("ValidToken(%q) = true", s)
		}
	}
}

func TestDefaultIsValid(t *testing.T) {
	c := Default()
	c.Normalize()
	if err := c.Validate(); err != nil {
		t.Fatalf("default config invalid: %v", err)
	}
	if c.Language != "ru" && c.Language != "en" {
		t.Errorf("default language %q", c.Language)
	}
}

func TestValidateRejects(t *testing.T) {
	c := Default()
	c.Tunnel.Provider = TunnelManual
	c.Tunnel.PublicURL = "http://insecure.example"
	if c.Validate() == nil {
		t.Error("manual tunnel over http accepted")
	}
	// A hand-edited unknown provider falls back to the default on load
	// (setters reject it before it gets here).
	c = Default()
	c.Tunnel.Provider = "carrier-pigeon"
	c.Normalize()
	if c.Tunnel.Provider != TunnelCloudflared {
		t.Errorf("unknown provider normalised to %q", c.Tunnel.Provider)
	}
	c = Default()
	c.AdminID = -5
	if c.Validate() == nil {
		t.Error("negative admin id accepted")
	}
}

func TestNormalizeClamps(t *testing.T) {
	c := Default()
	c.Security.ElevationMinutes = 0
	c.Shell.TimeoutSeconds = -1
	c.Language = "klingon"
	c.Normalize()
	if c.Security.ElevationMinutes <= 0 || c.Shell.TimeoutSeconds <= 0 {
		t.Errorf("not clamped: %+v %+v", c.Security, c.Shell)
	}
	if c.Language != "ru" && c.Language != "en" {
		t.Errorf("language %q", c.Language)
	}
}

func TestStorePermissionsAndRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cfg")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s.Secrets().PathSecret == "" || len(s.Secrets().PathSecret) < 24 {
		t.Fatal("no path secret generated")
	}
	if _, err := s.Update(func(c *Config) error { c.AdminID = 4242; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateSecrets(func(x *Secrets) error { x.BotToken = "123456789:AAH-abcdefghijklmnopqrstuvwxyz0123456"; return nil }); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"config.json", "secrets.json"} {
		st, err := os.Stat(filepath.Join(dir, f))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v, want 0600", f, st.Mode().Perm())
		}
	}
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v, want 0700", st.Mode().Perm())
	}
	secret := s.Secrets().PathSecret
	s2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s2.Get().AdminID != 4242 || s2.Secrets().BotToken == "" || s2.Secrets().PathSecret != secret {
		t.Fatal("values not persisted")
	}
	// An invalid update must not be written or kept.
	if _, err := s2.Update(func(c *Config) error { c.Tunnel.Provider = TunnelManual; c.Tunnel.PublicURL = "http://x"; return nil }); err == nil {
		t.Fatal("invalid update accepted")
	}
	if s2.Get().Tunnel.Provider == TunnelManual {
		t.Fatal("invalid value kept in memory")
	}
	s3, _ := Open(dir)
	if s3.Get().Tunnel.Provider == TunnelManual {
		t.Fatal("invalid value written to disk")
	}
}

func TestMaskToken(t *testing.T) {
	m := MaskToken("123456789:AAH-abcdefghijklmnopqrstuvwxyz0123456")
	if m == "" || utf8.RuneCountInString(m) > 24 || strings.Contains(m, "abcdefghijklmnop") {
		t.Fatalf("mask = %q", m)
	}
}

// Only Russian and English remain: an older Uzbek or auto setting becomes
// the default for the computer's language.
func TestLanguageDefaultAndMigration(t *testing.T) {
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	for _, c := range []struct{ locale, setting, want string }{
		{"ru_RU.UTF-8", "uz", "ru"},
		{"ru_RU.UTF-8", "auto", "ru"},
		{"en_US.UTF-8", "uz", "en"},
		{"uz_UZ.UTF-8", "", "en"},
		{"ru_RU.UTF-8", "en", "en"}, // a choice is kept
		{"en_US.UTF-8", "ru", "ru"},
	} {
		t.Setenv("LANG", c.locale)
		cfg := Default()
		cfg.Language = c.setting
		cfg.Normalize()
		if cfg.Language != c.want {
			t.Errorf("LANG=%s language %q → %q, want %q", c.locale, c.setting, cfg.Language, c.want)
		}
	}
}
