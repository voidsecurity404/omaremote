package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDamagedFilesAreRecovered(t *testing.T) {
	for _, junk := range []string{"", `{"admin_id": 42, "lang`} {
		dir := t.TempDir()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = s.Update(func(c *Config) error { c.AdminID = 42; return nil })
		_ = s.UpdateSecrets(func(x *Secrets) error { x.BotToken, x.PinHash = "tok", "new"; return nil })
		for _, f := range []string{"config.json", "secrets.json"} {
			if err := os.WriteFile(filepath.Join(dir, f), []byte(junk), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		s, err = Open(dir)
		if err != nil {
			t.Fatalf("the daemon would not start: %v", err)
		}
		if x := s.Secrets(); s.Get().AdminID != 42 || x.BotToken != "tok" || x.PinHash != "new" || len(s.Restored) != 2 {
			t.Fatalf("lost settings after %q: %+v %v", junk, s.Get().AdminID, s.Restored)
		}
		if _, err := os.Stat(filepath.Join(dir, "config.json.broken")); err != nil {
			t.Fatal("the damaged file was not kept")
		}
		if s, err = Open(dir); err != nil || s.Restored != nil {
			t.Fatalf("not repaired: %v %v", err, s.Restored)
		}
	}
	// A file removed on purpose does not come back.
	dir := t.TempDir()
	s, _ := Open(dir)
	_ = s.UpdateSecrets(func(x *Secrets) error { x.PinHash = "old"; return nil })
	_ = os.Remove(filepath.Join(dir, "secrets.json"))
	if s, _ = Open(dir); s.Secrets().PinHash != "" {
		t.Fatal("a deleted PIN came back")
	}
	st, _ := os.Stat(filepath.Join(dir, "secrets.json.bak"))
	if st.Mode().Perm() != 0o600 {
		t.Fatal("the copy can be read by others")
	}
}
