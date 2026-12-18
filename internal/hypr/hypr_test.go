package hypr

import (
	"errors"
	"testing"
)

func TestLuaString(t *testing.T) {
	for in, want := range map[string]string{
		`firefox`:           `"firefox"`,
		`sh -c "a\b"`:       `"sh -c \"a\\b\""`,
		"x\ty":              `"x\009y"`,
		`]] ) os.exit() --`: `"]] ) os.exit() --"`,
	} {
		if got := luaString(in); got != want {
			t.Errorf("luaString(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestIsLuaRefusal(t *testing.T) {
	if !isLuaRefusal(errors.New(`error: 3 [string "return hl.dispatch(movecursor 1534 352)"]:1: ')' expected near '1534'`)) {
		t.Fatal("the Lua parse error was not recognised")
	}
	if isLuaRefusal(errors.New("Invalid dispatcher")) || isLuaRefusal(nil) {
		t.Fatal("a classic error was taken for a Lua one")
	}
}

func TestLayoutSize(t *testing.T) {
	if w, h := (Monitor{Width: 2880, Height: 1800, Scale: 2}).LayoutSize(); w != 1440 || h != 900 {
		t.Fatalf("plain: %v x %v", w, h)
	}
	if w, h := (Monitor{Width: 2880, Height: 1800, Scale: 2, Transform: 1}).LayoutSize(); w != 900 || h != 1440 {
		t.Fatalf("rotated: %v x %v", w, h)
	}
}
