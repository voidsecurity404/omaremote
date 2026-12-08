package auth

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

const token = "123456789:AAH-test_token_for_unit_tests_0123456789"

func initData(userID int64, at time.Time) string {
	return SignInitData(token, map[string]string{
		"auth_date": strconv.FormatInt(at.Unix(), 10),
		"query_id":  "AAHtest",
		"user":      `{"id":` + strconv.FormatInt(userID, 10) + `,"first_name":"Ali","username":"ali","language_code":"uz"}`,
	})
}

func TestValidateInitData(t *testing.T) {
	now := time.Now()
	const admin = 4242
	u, err := ValidateInitData(initData(admin, now), token, admin, time.Hour, now)
	if err != nil {
		t.Fatalf("valid initData rejected: %v", err)
	}
	if u.ID != admin || u.Username != "ali" {
		t.Fatalf("user = %+v", u)
	}

	cases := []struct {
		name string
		data string
		tok  string
		want error
	}{
		{"other user", initData(777, now), token, ErrNotAdmin},
		{"wrong bot token", initData(admin, now), "999:AAH-another_token_value_0000000000000", ErrBadSignature},
		{"expired", initData(admin, now.Add(-2*time.Hour)), token, ErrExpired},
		{"from the future", initData(admin, now.Add(time.Hour)), token, ErrExpired},
		{"empty", "", token, ErrMalformed},
		{"no hash", "auth_date=1&user=%7B%7D", token, ErrMalformed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ValidateInitData(c.data, c.tok, admin, time.Hour, now)
			if !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
		})
	}
}

func TestValidateInitDataTampered(t *testing.T) {
	now := time.Now()
	data := initData(4242, now)
	v, _ := url.ParseQuery(data)
	// Swap the user for another while keeping the admin's hash.
	v.Set("user", `{"id":4242,"first_name":"Mallory"}`)
	if _, err := ValidateInitData(v.Encode(), token, 4242, time.Hour, now); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("tampered user accepted: %v", err)
	}
	// Duplicate keys must not be accepted either.
	dup := data + "&user=" + url.QueryEscape(`{"id":1}`)
	if _, err := ValidateInitData(dup, token, 4242, time.Hour, now); err == nil {
		t.Fatal("duplicate key accepted")
	}
}

func TestAdminZeroNeverMatches(t *testing.T) {
	now := time.Now()
	if _, err := ValidateInitData(initData(0, now), token, 0, time.Hour, now); err == nil {
		t.Fatal("admin 0 accepted")
	}
}

func TestPIN(t *testing.T) {
	for _, bad := range []string{"", "123", "1234567890123", "12a4", "١٢٣٤"} {
		if ValidPIN(bad) == nil {
			t.Errorf("ValidPIN(%q) accepted", bad)
		}
	}
	h, err := HashPIN("2580")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "pbkdf2-sha256$600000$") {
		t.Fatalf("hash format: %s", h)
	}
	if !VerifyPIN("2580", h) {
		t.Fatal("correct PIN rejected")
	}
	if VerifyPIN("2581", h) || VerifyPIN("", h) || VerifyPIN("2580", "garbage") {
		t.Fatal("wrong PIN accepted")
	}
	h2, _ := HashPIN("2580")
	if h == h2 {
		t.Fatal("PIN hashes are not salted")
	}
}

func TestBiometric(t *testing.T) {
	secret, hash := NewBiometricSecret()
	if len(secret) < 40 {
		t.Fatalf("secret too short: %q", secret)
	}
	if !VerifyBiometric(secret, hash) {
		t.Fatal("secret rejected")
	}
	if VerifyBiometric(secret+"x", hash) || VerifyBiometric("", hash) || VerifyBiometric(secret, "") {
		t.Fatal("bad secret accepted")
	}
}

func TestLimiter(t *testing.T) {
	now := time.Now()
	l := NewLimiter(3, time.Minute, 15*time.Minute)
	l.now = func() time.Time { return now }
	if l.Fail("k") || l.Fail("k") {
		t.Fatal("locked too early")
	}
	if !l.Fail("k") {
		t.Fatal("third failure did not lock")
	}
	if locked, _ := l.Locked("k"); !locked {
		t.Fatal("not locked")
	}
	if locked, _ := l.Locked("other"); locked {
		t.Fatal("unrelated key locked")
	}
	now = now.Add(16 * time.Minute)
	if locked, _ := l.Locked("k"); locked {
		t.Fatal("lockout did not expire")
	}
	// Failures outside the window do not add up.
	l.Fail("w")
	now = now.Add(2 * time.Minute)
	l.Fail("w")
	now = now.Add(2 * time.Minute)
	if l.Fail("w") {
		t.Fatal("old failures counted")
	}
	// Reset clears.
	l.Fail("r")
	l.Fail("r")
	l.Reset("r")
	if l.Fail("r") {
		t.Fatal("reset ignored")
	}
}

func TestSessions(t *testing.T) {
	s := NewSessions(time.Hour, 24*time.Hour)
	a := s.Create(1, "Telegram/iOS", "1.2.3.4")
	if a.Token == "" || len(a.Token) < 32 {
		t.Fatalf("weak token %q", a.Token)
	}
	got, ok := s.Get(a.Token)
	if !ok || got.UserID != 1 {
		t.Fatal("session not found")
	}
	if got.Elevated(time.Now()) {
		t.Fatal("new session elevated")
	}
	s.Elevate(a.Token, time.Minute)
	got, _ = s.Get(a.Token)
	if !got.Elevated(time.Now()) || got.Elevated(time.Now().Add(2*time.Minute)) {
		t.Fatal("elevation window wrong")
	}
	b := s.Create(1, "web", "5.6.7.8")
	list := s.List(a.Token)
	if len(list) != 2 {
		t.Fatalf("list = %d", len(list))
	}
	for _, i := range list {
		if strings.Contains(i.ID, a.Token) || strings.Contains(i.ID, b.Token) {
			t.Fatal("session list leaks tokens")
		}
		if i.Current != (i.ID == SessionID(a.Token)) {
			t.Fatal("current flag wrong")
		}
	}
	if !s.Revoke(SessionID(b.Token)) {
		t.Fatal("revoke failed")
	}
	if _, ok := s.Get(b.Token); ok {
		t.Fatal("revoked session still valid")
	}
	if n := s.RevokeAll(); n != 1 {
		t.Fatalf("RevokeAll = %d", n)
	}
	if _, ok := s.Get(a.Token); ok {
		t.Fatal("session survived RevokeAll")
	}
}

func TestSessionIdleExpiry(t *testing.T) {
	s := NewSessions(50*time.Millisecond, time.Hour)
	a := s.Create(1, "", "")
	time.Sleep(80 * time.Millisecond)
	if _, ok := s.Get(a.Token); ok {
		t.Fatal("idle session still valid")
	}
}
