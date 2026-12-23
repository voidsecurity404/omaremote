package web

import (
	"errors"
	"net/http"
	"os"
	"sync"
	"time"

	"omaremote/internal/auth"
	"omaremote/internal/config"
	"omaremote/internal/core"
	"omaremote/internal/version"
)

type meResponse struct {
	User          *auth.WebAppUser `json:"user,omitempty"`
	Token         string           `json:"token,omitempty"`
	ExpiresIn     int              `json:"expires_in,omitempty"`
	Hostname      string           `json:"hostname"`
	Version       string           `json:"version"`
	Language      string           `json:"language"`
	PinSet        bool             `json:"pin_set"`
	BiometricSet  bool             `json:"biometric_set"`
	SecondFactor  bool             `json:"second_factor"`
	SetupRequired bool             `json:"setup_required"`
	Unlocked      bool             `json:"unlocked"`
	Elevated      bool             `json:"elevated"`
	ElevatedUntil *time.Time       `json:"elevated_until,omitempty"`
	ElevationMins int              `json:"elevation_minutes"`
}

func (s *Server) me(sess auth.Session) meResponse {
	sec := s.host.Store().Secrets()
	cfg := s.host.Config()
	host, _ := os.Hostname()
	r := meResponse{
		Hostname: host, Version: version.String(), Language: s.host.Lang(),
		PinSet: sec.PinHash != "", BiometricSet: sec.BiometricHash != "",
		SecondFactor: core.NeedsSecondFactor(sec), SetupRequired: !core.NeedsSecondFactor(sec),
		Unlocked: sess.Unlocked && core.NeedsSecondFactor(sec), Elevated: s.elevated(sess),
		ElevationMins: cfg.Security.ElevationMinutes,
	}
	if sess.Elevated(time.Now()) {
		u := sess.ElevatedUntil
		r.ElevatedUntil = &u
	}
	return r
}

func (s *Server) handleAuth(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if locked, until := s.authLim.Locked(ip); locked {
		writeErr(w, http.StatusTooManyRequests, "locked", s.t("err.too_many", until.Format("15:04")))
		return
	}
	var req struct {
		InitData string `json:"init_data"`
	}
	if err := readJSON(r, &req); err != nil {
		s.fail(w, err)
		return
	}
	cfg := s.host.Config()
	sec := s.host.Store().Secrets()
	maxAge := time.Duration(cfg.Security.InitDataMaxAgeMinutes) * time.Minute
	user, err := auth.ValidateInitData(req.InitData, sec.BotToken, cfg.AdminID, maxAge, time.Now())
	if err != nil {
		// Expired initData carries a valid signature: a page left open for long,
		// not an attack. Counting it would lock the admin out of a fresh login.
		if !errors.Is(err, auth.ErrExpired) && s.authLim.Fail(ip) {
			s.host.SecurityEvent("webapp", "login lockout for "+ip+" after repeated invalid attempts")
		}
		status := http.StatusUnauthorized
		code := "invalid"
		switch {
		case errors.Is(err, auth.ErrExpired):
			code = "expired"
		case errors.Is(err, auth.ErrNotAdmin):
			code = "not_admin"
			status = http.StatusForbidden
			s.host.SecurityEvent("webapp", "a non-admin Telegram account opened the WebApp from "+ip)
		case errors.Is(err, auth.ErrBadSignature):
			s.host.SecurityEvent("webapp", "forged WebApp login attempt from "+ip)
		}
		s.audit("auth", ip+" "+err.Error(), err)
		writeErr(w, status, code, err.Error())
		return
	}
	s.authLim.Reset(ip)
	sess := s.host.Sessions().Create(user.ID, r.UserAgent(), ip)
	s.audit("auth", ip, nil)
	s.host.Changed()
	resp := s.me(*sess)
	resp.User = user
	resp.Token = sess.Token
	resp.ExpiresIn = cfg.Security.SessionIdleMinutes * 60
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.me(session(r)))
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.host.Sessions().Revoke(auth.SessionID(session(r).Token))
	s.host.Changed()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) failedFactor(w http.ResponseWriter, what string, tripped bool) {
	if tripped {
		s.host.SecurityEvent("webapp", "second-factor lockout after repeated wrong "+what)
	} else {
		s.host.SecurityEvent("webapp", "wrong "+what)
	}
	msg := s.t("err.wrong_pin")
	if what == "biometric" {
		msg = s.t("err.wrong_biometric")
	}
	writeErr(w, http.StatusForbidden, "wrong_"+what, msg)
}

// handleElevate checks a biometric secret or the PIN.
func (s *Server) handleElevate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PIN       string `json:"pin"`
		Biometric string `json:"biometric"`
	}
	if err := readJSON(r, &req); err != nil {
		s.fail(w, err)
		return
	}
	sec := s.host.Store().Secrets()
	what := "pin"
	if req.Biometric != "" {
		what = "biometric"
	}
	try := s.host.PINLimiter().Try("webapp", func() bool {
		if what == "biometric" {
			return auth.VerifyBiometric(req.Biometric, sec.BiometricHash)
		}
		return req.PIN != "" && sec.PinHash != "" && auth.VerifyPIN(req.PIN, sec.PinHash)
	})
	if try.Locked {
		writeErr(w, http.StatusTooManyRequests, "locked", s.t("err.too_many", try.Until.Format("15:04")))
		return
	}
	if !try.OK {
		s.audit("elevate", what, errors.New("rejected"))
		s.failedFactor(w, what, try.Tripped)
		return
	}
	sess := session(r)
	mins := s.host.Config().Security.ElevationMinutes
	s.host.Sessions().Elevate(sess.Token, time.Duration(mins)*time.Minute)
	s.audit("elevate", what, nil)
	sess, _ = s.host.Sessions().Get(sess.Token)
	writeJSON(w, http.StatusOK, s.me(sess))
}

// handleBiometricRegister issues a new biometric secret. The first one may be
// registered by a fresh session (trust on first use, announced in Telegram);
// replacing one needs the existing factor.
func (s *Server) handleBiometricRegister(w http.ResponseWriter, r *http.Request) {
	sec := s.host.Store().Secrets()
	sess := session(r)
	if core.NeedsSecondFactor(sec) && !sess.Elevated(time.Now()) {
		writeErr(w, http.StatusForbidden, "elevation_required", s.t("err.confirm_current"))
		return
	}
	secret, hash := auth.NewBiometricSecret()
	err := s.host.Store().UpdateSecrets(func(x *config.Secrets) error { x.BiometricHash = hash; return nil })
	s.audit("biometric.register", "", err)
	if err != nil {
		s.fail(w, err)
		return
	}
	mins := s.host.Config().Security.ElevationMinutes
	s.host.Sessions().Elevate(sess.Token, time.Duration(mins)*time.Minute)
	if n := s.host.Notifier(); n != nil {
		go n.SendText(s.t("alert.biometric"))
	}
	s.host.FactorsChanged()
	writeJSON(w, http.StatusOK, map[string]string{"secret": secret})
}

// lastFactor refuses to remove the only lock left: the panel would then be
// open to whoever gets into the Telegram account.
func (s *Server) lastFactor(w http.ResponseWriter, other string) bool {
	if other == "" {
		writeErr(w, http.StatusConflict, "last_factor", s.t("err.last_factor"))
		return true
	}
	return false
}

func (s *Server) handleBiometricDelete(w http.ResponseWriter, r *http.Request) {
	if s.lastFactor(w, s.host.Store().Secrets().PinHash) {
		return
	}
	err := s.host.Store().UpdateSecrets(func(x *config.Secrets) error { x.BiometricHash = ""; return nil })
	s.audit("biometric.delete", "", err)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.host.FactorsChanged()
	writeJSON(w, http.StatusOK, s.me(session(r)))
}

func (s *Server) handlePinSet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PIN string `json:"pin"`
	}
	if err := readJSON(r, &req); err != nil {
		s.fail(w, err)
		return
	}
	sec := s.host.Store().Secrets()
	if sess := session(r); core.NeedsSecondFactor(sec) && !sess.Elevated(time.Now()) {
		writeErr(w, http.StatusForbidden, "elevation_required", s.t("err.confirm_current"))
		return
	}
	hash, err := auth.HashPIN(req.PIN)
	if err != nil {
		s.fail(w, err)
		return
	}
	err = s.host.Store().UpdateSecrets(func(x *config.Secrets) error { x.PinHash = hash; return nil })
	s.audit("pin.set", "", err)
	if err != nil {
		s.fail(w, err)
		return
	}
	if n := s.host.Notifier(); n != nil {
		go n.SendText(s.t("alert.pin_changed", "WebApp"))
	}
	sess := session(r)
	// Whoever knew the old PIN must not stay signed in.
	s.host.Sessions().RevokeOthers(sess.Token)
	mins := s.host.Config().Security.ElevationMinutes
	s.host.Sessions().Elevate(sess.Token, time.Duration(mins)*time.Minute)
	sess, _ = s.host.Sessions().Get(sess.Token)
	s.host.FactorsChanged()
	writeJSON(w, http.StatusOK, s.me(sess))
}

func (s *Server) handlePinDelete(w http.ResponseWriter, r *http.Request) {
	if s.lastFactor(w, s.host.Store().Secrets().BiometricHash) {
		return
	}
	err := s.host.Store().UpdateSecrets(func(x *config.Secrets) error { x.PinHash = ""; return nil })
	s.audit("pin.delete", "", err)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.host.FactorsChanged()
	writeJSON(w, http.StatusOK, s.me(session(r)))
}

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.host.Sessions().List(session(r).Token))
}

func (s *Server) handleSessionRevoke(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "all" {
		n := s.host.Sessions().RevokeAll()
		s.audit("sessions.revoke_all", "", nil)
		s.host.FactorsChanged()
		writeJSON(w, http.StatusOK, map[string]int{"revoked": n})
		return
	}
	ok := s.host.Sessions().Revoke(id)
	s.audit("sessions.revoke", id, nil)
	s.host.Changed()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": ok})
}

// linkStore holds one-time download links (Telegram.WebApp.downloadFile and
// <a download> cannot send an Authorization header).
type linkStore struct {
	mu    sync.Mutex
	links map[string]linkEntry
}

type linkEntry struct {
	path    string
	expires time.Time
}

func newLinkStore() *linkStore { return &linkStore{links: map[string]linkEntry{}} }

func (l *linkStore) add(path string) string {
	tok := config.RandomHex(24)
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	for k, v := range l.links {
		if now.After(v.expires) {
			delete(l.links, k)
		}
	}
	l.links[tok] = linkEntry{path: path, expires: now.Add(5 * time.Minute)}
	return tok
}

// peek looks a link up without using it (HEAD requests).
func (l *linkStore) peek(tok string) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.links[tok]
	if !ok || time.Now().After(e.expires) {
		return "", false
	}
	return e.path, true
}

func (l *linkStore) take(tok string) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.links[tok]
	delete(l.links, tok)
	if !ok || time.Now().After(e.expires) {
		return "", false
	}
	return e.path, true
}
