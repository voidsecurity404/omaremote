package config

import "testing"

func TestMacrosDoNotInheritDefaults(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Get().Macros) != len(Default().Macros) {
		t.Fatal("a fresh installation has no default macros")
	}
	for _, list := range [][]Macro{{{ID: "x", Name: "X", Command: "true"}}, {}} {
		if _, err := s.Update(func(c *Config) error { c.Macros = list; return nil }); err != nil {
			t.Fatal(err)
		}
		if s, err = Open(dir); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 2; i++ { // after opening, then after a reload
			got := s.Get().Macros
			if len(got) != len(list) || (len(list) > 0 && got[0] != list[0]) {
				t.Fatalf("macros = %+v, want %+v", got, list)
			}
			if err := s.Reload(); err != nil {
				t.Fatal(err)
			}
		}
	}
}
