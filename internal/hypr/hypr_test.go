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
