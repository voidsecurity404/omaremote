// Package auth authenticates the Telegram WebApp and guards dangerous
// actions behind a second factor.
//
// Flow:
//  1. The WebApp posts Telegram's initData. It is verified with the
//     HMAC-SHA256 scheme from the Bot API docs (key = HMAC("WebAppData",
//     bot token)), the user must be the configured admin, and auth_date must
//     be recent.
//  2. A random session token is issued. It expires after an idle period and
//     an absolute lifetime.
//  3. Dangerous endpoints additionally need the session to be "elevated" by a
//     biometric token (Telegram BiometricManager) or the PIN.
package auth

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"omaremote/internal/i18n"
)

// WebAppUser is the user object inside initData.
type WebAppUser struct {
	ID           int64  `json:"id"`
	FirstName    string `json:"first_name"`
	LastName     string `json:"last_name"`
	Username     string `json:"username"`
	LanguageCode string `json:"language_code"`
	PhotoURL     string `json:"photo_url"`
}

// Errors returned by ValidateInitData.
var (
	ErrBadSignature = errors.New("initData signature is invalid")
	ErrExpired      = errors.New("initData is too old; reopen the WebApp")
	ErrNotAdmin     = errors.New("this Telegram account is not the admin")
	ErrMalformed    = errors.New("initData is malformed")
)

// ValidateInitData verifies initData and returns its user.
func ValidateInitData(initData, botToken string, adminID int64, maxAge time.Duration, now time.Time) (*WebAppUser, error) {
	if initData == "" || len(initData) > 8192 || botToken == "" {
		return nil, ErrMalformed
	}
	vals, err := url.ParseQuery(initData)
	if err != nil {
		return nil, ErrMalformed
	}
	gotHash := vals.Get("hash")
	if len(gotHash) != 64 {
		return nil, ErrMalformed
	}
	keys := make([]string, 0, len(vals))
	for k := range vals {
		if k == "hash" {
			continue
		}
		if len(vals[k]) != 1 {
			return nil, ErrMalformed
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(vals.Get(k))
	}
	secret := hmacSHA256([]byte("WebAppData"), []byte(botToken))
	want := hmacSHA256(secret, []byte(b.String()))
	got, err := hex.DecodeString(gotHash)
	if err != nil || !hmac.Equal(want, got) {
		return nil, ErrBadSignature
	}
	authDate, err := strconv.ParseInt(vals.Get("auth_date"), 10, 64)
	if err != nil || authDate <= 0 {
		return nil, ErrMalformed
	}
	at := time.Unix(authDate, 0)
	if now.Sub(at) > maxAge || at.Sub(now) > 5*time.Minute {
		return nil, ErrExpired
	}
	var u WebAppUser
	if err := json.Unmarshal([]byte(vals.Get("user")), &u); err != nil || u.ID == 0 {
		return nil, ErrMalformed
	}
	if adminID == 0 || u.ID != adminID {
		return nil, ErrNotAdmin
	}
	return &u, nil
}

// SignInitData builds a valid initData string. Tests and the self-check use it.
func SignInitData(botToken string, fields map[string]string) string {
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(k + "=" + fields[k])
	}
	secret := hmacSHA256([]byte("WebAppData"), []byte(botToken))
	h := hex.EncodeToString(hmacSHA256(secret, []byte(b.String())))
	v := url.Values{}
	for k, val := range fields {
		v.Set(k, val)
	}
	v.Set("hash", h)
	return v.Encode()
}

func hmacSHA256(key, msg []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write(msg)
	return m.Sum(nil)
}

// Session is an authenticated WebApp session.
type Session struct {
	Token         string
	UserID        int64
	Created       time.Time
	LastSeen      time.Time
	ElevatedUntil time.Time
	// Unlocked: the second factor was given at least once in this session.
	// The WebApp shows nothing else until then.
	Unlocked  bool
	UserAgent string
	IP        string

	done chan struct{}
}

// Done is closed when the session ends (revoked, expired or replaced).
func (s Session) Done() <-chan struct{} { return s.done }

// Elevated reports whether a second factor was given recently.
func (s Session) Elevated(now time.Time) bool { return now.Before(s.ElevatedUntil) }

// SessionInfo is a session as shown to the user (no token).
type SessionInfo struct {
	ID       string    `json:"id"`
	Created  time.Time `json:"created"`
	LastSeen time.Time `json:"last_seen"`
	Elevated bool      `json:"elevated"`
	Agent    string    `json:"agent"`
	IP       string    `json:"ip"`
	Current  bool      `json:"current"`
}

// Sessions stores live sessions in memory; a daemon restart signs everyone out.
type Sessions struct {
	mu       sync.Mutex
	m        map[string]*Session
	idle     time.Duration
	lifetime time.Duration
	now      func() time.Time
}

// NewSessions creates a store.
func NewSessions(idle, lifetime time.Duration) *Sessions {
	return &Sessions{m: map[string]*Session{}, idle: idle, lifetime: lifetime, now: time.Now}
}

// SetLimits changes the expiry policy.
func (s *Sessions) SetLimits(idle, lifetime time.Duration) {
	s.mu.Lock()
	s.idle, s.lifetime = idle, lifetime
	s.mu.Unlock()
}

// Create issues a token.
func (s *Sessions) Create(userID int64, agent, ip string) *Session {
	tok := make([]byte, 32)
	if _, err := rand.Read(tok); err != nil {
		panic(err)
	}
	now := s.now()
	sess := &Session{Token: base64.RawURLEncoding.EncodeToString(tok), UserID: userID, Created: now, LastSeen: now, UserAgent: truncate(agent, 160), IP: ip, done: make(chan struct{})}
	s.mu.Lock()
	s.gcLocked(now)
	if len(s.m) >= 32 { // cap: drop the stalest
		var oldest *Session
		for _, v := range s.m {
			if oldest == nil || v.LastSeen.Before(oldest.LastSeen) {
				oldest = v
			}
		}
		s.dropLocked(oldest.Token)
	}
	s.m[sess.Token] = sess
	s.mu.Unlock()
	return sess
}

// Get validates a token and refreshes its idle timer. It returns a copy.
func (s *Sessions) Get(token string) (Session, bool) {
	if token == "" {
		return Session{}, false
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.m[token]
	if !ok {
		return Session{}, false
	}
	if now.Sub(sess.LastSeen) > s.idle || now.Sub(sess.Created) > s.lifetime {
		s.dropLocked(token)
		return Session{}, false
	}
	sess.LastSeen = now
	return *sess, true
}

// Elevate marks a session as having passed the second factor.
func (s *Sessions) Elevate(token string, d time.Duration) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, ok := s.m[token]; ok {
		sess.ElevatedUntil = s.now().Add(d)
		sess.Unlocked = true
		return sess.ElevatedUntil
	}
	return time.Time{}
}

// Revoke ends one session by its public id (see SessionID).
func (s *Sessions) Revoke(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for tok := range s.m {
		if SessionID(tok) == id {
			s.dropLocked(tok)
			return true
		}
	}
	return false
}

// RevokeAll ends every session and returns how many there were.
func (s *Sessions) RevokeAll() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.m)
	for tok := range s.m {
		s.dropLocked(tok)
	}
	return n
}

// RevokeOthers ends every session except the one with token keep.
func (s *Sessions) RevokeOthers(keep string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for tok := range s.m {
		if tok != keep {
			s.dropLocked(tok)
			n++
		}
	}
	return n
}

// dropLocked forgets a session and tells whoever holds it (open WebSockets).
func (s *Sessions) dropLocked(token string) {
	if sess, ok := s.m[token]; ok {
		delete(s.m, token)
		close(sess.done)
	}
}

// List describes live sessions.
func (s *Sessions) List(current string) []SessionInfo {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gcLocked(now)
	out := make([]SessionInfo, 0, len(s.m))
	for tok, v := range s.m {
		out = append(out, SessionInfo{ID: SessionID(tok), Created: v.Created, LastSeen: v.LastSeen, Elevated: v.Elevated(now), Agent: v.UserAgent, IP: v.IP, Current: tok == current})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastSeen.After(out[j].LastSeen) })
	return out
}

// Count returns the number of live sessions.
func (s *Sessions) Count() int {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gcLocked(now)
	return len(s.m)
}

func (s *Sessions) gcLocked(now time.Time) {
	for tok, v := range s.m {
		if now.Sub(v.LastSeen) > s.idle || now.Sub(v.Created) > s.lifetime {
			s.dropLocked(tok)
		}
	}
}

// SessionID is a non-secret identifier derived from a token.
func SessionID(token string) string {
	h := sha256.Sum256([]byte("omaremote-session:" + token))
	return hex.EncodeToString(h[:6])
}

// --- second factor ---------------------------------------------------------

const pinIterations = 600_000

// HashPIN derives a storable hash of a PIN.
func HashPIN(pin string) (string, error) {
	if err := ValidPIN(pin); err != nil {
		return "", err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := pbkdf2.Key(sha256.New, pin, salt, pinIterations, 32)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", pinIterations, base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

// ValidPIN enforces 4–12 digits.
func ValidPIN(pin string) error {
	if len(pin) < 4 || len(pin) > 12 {
		return i18n.Err("err.pin_length")
	}
	for _, r := range pin {
		if r < '0' || r > '9' {
			return i18n.Err("err.pin_digits")
		}
	}
	return nil
}

// VerifyPIN checks pin against a hash from HashPIN.
func VerifyPIN(pin, stored string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < 1000 {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[2])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[3])
	if err1 != nil || err2 != nil {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, pin, salt, iter, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

// NewBiometricSecret returns a fresh secret for BiometricManager storage and
// the hash to keep on the server.
func NewBiometricSecret() (secret, hash string) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	secret = base64.RawURLEncoding.EncodeToString(b)
	return secret, HashBiometric(secret)
}

// HashBiometric hashes a high-entropy biometric secret.
func HashBiometric(secret string) string {
	h := sha256.Sum256([]byte("omaremote-biometric:" + secret))
	return hex.EncodeToString(h[:])
}

// VerifyBiometric compares a presented secret to the stored hash.
func VerifyBiometric(secret, stored string) bool {
	if secret == "" || stored == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(HashBiometric(secret)), []byte(stored)) == 1
}

// --- brute-force protection ---------------------------------------------------

// Limiter locks a key out after too many failures in a window.
type Limiter struct {
	tryMu   sync.Mutex // serialises Try
	mu      sync.Mutex
	fails   map[string][]time.Time
	locked  map[string]time.Time
	max     int
	window  time.Duration
	lockout time.Duration
	now     func() time.Time
}

// NewLimiter allows max failures per window, then locks for lockout.
func NewLimiter(max int, window, lockout time.Duration) *Limiter {
	return &Limiter{fails: map[string][]time.Time{}, locked: map[string]time.Time{}, max: max, window: window, lockout: lockout, now: time.Now}
}

// Locked reports whether key is locked out and until when.
func (l *Limiter) Locked(key string) (bool, time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	until, ok := l.locked[key]
	if ok && l.now().Before(until) {
		return true, until
	}
	delete(l.locked, key)
	return false, time.Time{}
}

// Fail records a failure and reports whether it triggered a lockout.
func (l *Limiter) Fail(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	list := l.fails[key][:0]
	for _, t := range l.fails[key] {
		if now.Sub(t) < l.window {
			list = append(list, t)
		}
	}
	list = append(list, now)
	l.fails[key] = list
	if len(list) >= l.max {
		l.locked[key] = now.Add(l.lockout)
		delete(l.fails, key)
		return true
	}
	return false
}

// Attempt is the outcome of Limiter.Try.
type Attempt struct {
	OK      bool      // check succeeded
	Locked  bool      // key was locked out already; check did not run
	Tripped bool      // this failure triggered a lockout
	Until   time.Time // end of the lockout when Locked
}

// Try runs check unless key is locked out, and records the result. Attempts
// run one at a time: with "is it locked?" and "record the failure" as
// separate steps, many parallel guesses would all pass the first step before
// any of them is counted.
func (l *Limiter) Try(key string, check func() bool) Attempt {
	l.tryMu.Lock()
	defer l.tryMu.Unlock()
	if locked, until := l.Locked(key); locked {
		return Attempt{Locked: true, Until: until}
	}
	if check() {
		l.Reset(key)
		return Attempt{OK: true}
	}
	return Attempt{Tripped: l.Fail(key)}
}

// Reset clears failures after a success.
func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	delete(l.fails, key)
	l.mu.Unlock()
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
