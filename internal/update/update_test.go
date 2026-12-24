package update

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		cur, latest string
		want        bool
	}{
		{"v0.2.0", "v1.5.0", true}, {"v1.5.0", "v1.5.0", false}, {"1.10.0", "v1.9.9", false}, {"v1.9.9", "v1.10.0", true},
		{"v1.5.0-3-gabc", "v1.5.0", false}, {"unknown", "v1.5.0", false}, {"v1.0.0", "../../evil", false}, {"v1.0.0", "", false},
	} {
		if Newer(c.cur, c.latest) != c.want {
			t.Errorf("%s → %s", c.cur, c.latest)
		}
	}
}

func TestUnpackStaysInside(t *testing.T) {
	for _, h := range []tar.Header{
		{Name: "../evil", Typeflag: tar.TypeReg}, {Name: "/etc/evil", Typeflag: tar.TypeReg}, {Name: "rel/../../evil", Typeflag: tar.TypeReg},
		{Name: "other/x", Typeflag: tar.TypeReg}, {Name: "rel/link", Typeflag: tar.TypeSymlink, Linkname: "/etc"},
	} {
		d := t.TempDir()
		f, _ := os.Create(filepath.Join(d, "a.tgz"))
		z := gzip.NewWriter(f)
		w := tar.NewWriter(z)
		_ = w.WriteHeader(&h)
		w.Close()
		z.Close()
		f.Close()
		if unpack(f.Name(), filepath.Join(d, "out"), "rel") == nil {
			t.Errorf("unpacked %+v", h.Name)
		}
	}
}
