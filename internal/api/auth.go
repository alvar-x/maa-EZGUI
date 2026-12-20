package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/store"
	"golang.org/x/crypto/bcrypt"
)

const (
	sessionCookieName = "maa_ezgui_session"
	sessionTTL        = 14 * 24 * time.Hour
	authSettingKey    = "auth.password_hash"
)

type AuthManager struct {
	store      *store.Store
	cookieName string

	setupMu     sync.Mutex
	mu          sync.Mutex
	failWindow  map[string][]time.Time
	maxFailures int
	windowDur   time.Duration
}

func sanitizeCookieSuffix(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func NewAuthManager(st *store.Store, cookieSuffix ...string) *AuthManager {
	name := sessionCookieName
	if len(cookieSuffix) > 0 {
		if clean := sanitizeCookieSuffix(cookieSuffix[0]); clean != "" {
			name += "_" + clean
		}
	}
	return &AuthManager{
		store:       st,
		cookieName:  name,
		failWindow:  make(map[string][]time.Time),
		maxFailures: 8,
		windowDur:   5 * time.Minute,
	}
}

func (a *AuthManager) IsInitialized(ctx context.Context) (bool, error) {
	raw, err := a.store.GetSetting(ctx, authSettingKey)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(raw) != "", nil
}

func (a *AuthManager) SetupPassword(ctx context.Context, password string) error {
	// Only one request can initialize the password. Do not let a burst
	// of concurrent setup attempts each start a cost-12 hash.
	if !a.setupMu.TryLock() {
		return store.ErrConflict
	}
	defer a.setupMu.Unlock()
	// Cheap pre-check before running expensive bcrypt cost 12; InsertSettingIfAbsent remains the atomic guard.
	if initialized, err := a.IsInitialized(ctx); err != nil {
		return err
	} else if initialized {
		return store.ErrConflict
	}
	if len(password) < 8 {
		return errors.New("访问密码至少需要 8 位字符")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(string(hash))
	return a.store.InsertSettingIfAbsent(ctx, authSettingKey, string(b))
}

func (a *AuthManager) ChangePassword(ctx context.Context, currentPassword, newPassword string) error {
	if len(newPassword) < 8 {
		return errors.New("新密码至少需要 8 位字符")
	}
	ok, err := a.VerifyPassword(ctx, currentPassword)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("current password is incorrect")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), 12)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(string(hash))
	return a.store.RotateSettingAndRevokeSessions(ctx, authSettingKey, string(b), time.Now().UTC().UnixMilli())
}

func (a *AuthManager) VerifyPassword(ctx context.Context, password string) (bool, error) {
	if len(password) > 72 {
		return false, nil
	}
	raw, err := a.store.GetSetting(ctx, authSettingKey)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var hash string
	if err := json.Unmarshal([]byte(raw), &hash); err != nil {
		return false, err
	}
	err = bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
	if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) || errors.Is(err, bcrypt.ErrPasswordTooLong) {
		return false, nil
	}
	return err == nil, err
}

func (a *AuthManager) IssueSession(ctx context.Context, w http.ResponseWriter, r *http.Request) (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(buf)
	hash := hashToken(token)
	now := time.Now().UTC()
	exp := now.Add(sessionTTL)

	if err := a.store.CreateSession(ctx, hash, now.UnixMilli(), exp.UnixMilli()); err != nil {
		return "", err
	}

	http.SetCookie(w, &http.Cookie{
		Name:     a.cookieName,
		Value:    token,
		Path:     "/",
		Expires:  exp,
		MaxAge:   int(sessionTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPSRequest(r),
	})
	return token, nil
}

func (a *AuthManager) ClearCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     a.cookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPSRequest(r),
	})
}

func (a *AuthManager) ExtractToken(r *http.Request) string {
	if c, err := r.Cookie(a.cookieName); err == nil && c.Value != "" {
		return c.Value
	}
	authz := r.Header.Get("Authorization")
	if strings.HasPrefix(authz, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
	}
	return ""
}

func (a *AuthManager) AuthenticateRequest(r *http.Request) bool {
	tok := a.ExtractToken(r)
	if tok == "" {
		return false
	}
	return a.validSession(r.Context(), hashToken(tok))
}

func (a *AuthManager) validSession(ctx context.Context, hash string) bool {
	ok, err := a.store.ValidateSession(ctx, hash, time.Now().UnixMilli())
	return err == nil && ok
}

func (a *AuthManager) RevokeCurrent(r *http.Request) error {
	tok := a.ExtractToken(r)
	if tok == "" {
		return nil
	}
	return a.store.RevokeSession(r.Context(), hashToken(tok), time.Now().UTC().UnixMilli())
}

func (a *AuthManager) RevokeAll(ctx context.Context) error {
	return a.store.RevokeAllSessions(ctx, time.Now().UTC().UnixMilli())
}

// Called with mu held. Failures are appended in time order.
func (a *AuthManager) pruneExpired(cutoff time.Time) {
	if len(a.failWindow) <= 512 {
		return
	}
	for ip, failures := range a.failWindow {
		if len(failures) == 0 || !failures[len(failures)-1].After(cutoff) {
			delete(a.failWindow, ip)
		}
	}
}

func (a *AuthManager) CheckRateLimit(r *http.Request) bool {
	ip := clientIP(r)
	now := time.Now()
	cutoff := now.Add(-a.windowDur)

	a.mu.Lock()
	defer a.mu.Unlock()
	a.pruneExpired(cutoff)
	prev := a.failWindow[ip]
	kept := prev[:0]
	for _, ts := range prev {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) == 0 {
		delete(a.failWindow, ip)
		return true
	}
	a.failWindow[ip] = kept
	return len(kept) < a.maxFailures
}

func (a *AuthManager) RecordLoginFailure(r *http.Request) {
	ip := clientIP(r)
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	a.failWindow[ip] = append(a.failWindow[ip], now)
	a.pruneExpired(now.Add(-a.windowDur))
}

func (a *AuthManager) ClearLoginFailures(r *http.Request) {
	ip := clientIP(r)
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.failWindow, ip)
}

func hashToken(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

func isHTTPSRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
