package power

import "testing"

func TestParseDelay(t *testing.T) {
	for in, want := range map[string]string{"90s": "1m30s", "15m": "15m0s", "1h30m": "1h30m0s", "10": "10m0s", "now": "0s", "": "0s"} {
		if d, err := ParseDelay(in); err != nil || d.String() != want {
			t.Errorf("ParseDelay(%q) = %v, %v; want %s", in, d, err, want)
		}
	}
	for _, in := range []string{"-5m", "-10", "soon"} {
		if d, err := ParseDelay(in); err == nil {
			t.Errorf("ParseDelay(%q) = %v, want an error", in, d)
		}
	}
}
