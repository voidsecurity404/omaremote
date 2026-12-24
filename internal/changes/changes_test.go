package changes

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChanges(t *testing.T) {
	ctx, dir, st := context.Background(), t.TempDir(), t.TempDir()
	f := func(n string) string { return filepath.Join(dir, n) }
	write := func(p, s string) {
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	is := func(p, want string) {
		t.Helper()
		if b, _ := os.ReadFile(p); string(b) != want {
			t.Fatalf("%s holds %q, want %q", p, b, want)
		}
	}
	s := Open(st)
	write(f("run.sh"), "one\ntwo\nthree\n")
	_ = os.Chmod(f("run.sh"), 0o755)
	_ = os.Symlink(f("run.sh"), f("link"))
	for _, p := range []string{f("link"), f("new.txt"), f("denied")} {
		if err := s.Before(p); err != nil {
			t.Fatal(err)
		}
	}
	write(f("run.sh"), "one\n2\nthree\n")
	write(f("new.txt"), "hi")
	_ = s.Before(f("run.sh")) // a second edit keeps the first original
	write(f("run.sh"), "one\n2\nthree\n--flag\n")

	s = Open(st) // survives a restart
	l := s.List(ctx)
	if len(l) != 2 || l[0].Path != f("run.sh") || l[0].Added != 2 || l[0].Removed != 1 || l[1].Kind != "new" {
		t.Fatalf("%+v", l)
	}
	c, err := s.Get(ctx, l[0].ID)
	if err != nil || !strings.HasPrefix(c.Diff, "@@") || !strings.Contains(c.Diff, "\n-two\n+2\n") {
		t.Fatalf("%v %q", err, c.Diff)
	}
	undo, redo := s.Undo, s.Redo
	for _, x := range l {
		if _, err := undo(x.ID); err != nil {
			t.Fatal(err)
		}
	}
	is(f("run.sh"), "one\ntwo\nthree\n")
	if fi, _ := os.Stat(f("run.sh")); fi.Mode().Perm() != 0o755 {
		t.Fatal("mode lost")
	}
	if _, err := os.Stat(f("new.txt")); err == nil {
		t.Fatal("a file Claude made is still there")
	}
	if fi, _ := os.Lstat(f("link")); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link was replaced")
	}
	if got := s.List(ctx); len(got) != 2 || !got[0].Undone || got[0].Added != 2 {
		t.Fatalf("%+v", got)
	}
	if _, err := redo(l[1].ID); err != nil {
		t.Fatal(err)
	}
	is(f("new.txt"), "hi")
	write(f("run.sh"), "mine\n")
	if _, err := redo(l[0].ID); err == nil {
		t.Fatal("overwrote somebody's work")
	}
	is(f("run.sh"), "mine\n")

	if err := s.Accept([]string{l[0].ID, l[1].ID}); err != nil {
		t.Fatal(err)
	}
	if len(s.List(ctx)) != 0 {
		t.Fatal("not accepted")
	}
	_ = s.Accept([]string{s.list[0].ID})
	if es, _ := os.ReadDir(st); len(es) != 1 {
		t.Fatalf("copies left behind: %d", len(es))
	}
	if s.Before("relative") == nil || s.Before(dir) == nil {
		t.Fatal("accepted a relative path or a folder")
	}
	write(f("big"), strings.Repeat("x", maxSize+1))
	_ = s.Before(f("big"))
	if l := s.List(ctx); len(l) != 1 || !l[0].TooBig {
		t.Fatalf("%+v", l)
	} else if _, err := s.Undo(l[0].ID); err == nil {
		t.Fatal("undid a file that was not kept")
	}
	_ = os.WriteFile(filepath.Join(st, "index.json"), []byte("[{"), 0o600)
	if len(Open(st).List(ctx)) != 0 {
		t.Fatal("read a damaged list")
	}
}
