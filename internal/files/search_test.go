package files

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestSearch(t *testing.T) {
	d := t.TempDir()
	for _, p := range []string{"a/b/Tax Report 2025.pdf", "a/tax.txt", ".cache/tax report", "c/other"} {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(d, p)), 0o755)
		_ = os.WriteFile(filepath.Join(d, p), nil, 0o644)
	}
	_ = os.Symlink(d, filepath.Join(d, "a/loop"))
	n := func(q string, hidden bool) int {
		es, ok, err := Search(context.Background(), d, q, hidden)
		if err != nil || !ok {
			t.Fatal(err, ok)
		}
		return len(es)
	}
	if n("report TAX", false) != 1 || n("tax", false) != 2 || n("tax", true) != 3 || n("nothing", true) != 0 || n(" ", true) != 0 {
		t.Fatal("wrong results")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok, _ := Search(ctx, d, "tax", false); ok {
		t.Fatal("a cut-off search claims to be complete")
	}
	if _, _, err := Search(context.Background(), d+"/none", "x", false); err == nil {
		t.Fatal("no error for a missing folder")
	}
}
