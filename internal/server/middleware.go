package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/channyeintun/pos/internal/models"
)

type ctxKey int

const (
	ctxUser ctxKey = iota
	ctxCSRF
)

const (
	sessionCookie = "pos_session"
	csrfCookie    = "pos_csrf"
)

// currentUser returns the signed-in user, if any.
func currentUser(r *http.Request) models.User {
	u, _ := r.Context().Value(ctxUser).(models.User)
	return u
}

// csrfToken returns the token bound to this request.
func csrfToken(r *http.Request) string {
	t, _ := r.Context().Value(ctxCSRF).(string)
	return t
}

// protect requires a signed-in user and a valid CSRF token on writes.
func (s *Server) protect(next http.HandlerFunc) http.HandlerFunc {
	return s.authenticate(next, models.RoleCashier)
}

// manager requires manager or admin.
func (s *Server) manager(next http.HandlerFunc) http.HandlerFunc {
	return s.authenticate(next, models.RoleManager)
}

// admin requires admin.
func (s *Server) admin(next http.HandlerFunc) http.HandlerFunc {
	return s.authenticate(next, models.RoleAdmin)
}

func roleRank(role string) int {
	switch role {
	case models.RoleAdmin:
		return 3
	case models.RoleManager:
		return 2
	case models.RoleCashier:
		return 1
	}
	return 0
}

func (s *Server) authenticate(next http.HandlerFunc, minRole string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookie)
		if err != nil {
			s.redirectToLogin(w, r)
			return
		}
		user, err := s.store.SessionUser(r.Context(), cookie.Value)
		if err != nil {
			s.clearSessionCookie(w)
			s.redirectToLogin(w, r)
			return
		}
		if roleRank(user.Role) < roleRank(minRole) {
			s.forbidden(w, r, user)
			return
		}

		token, ok := s.ensureCSRF(w, r)
		if !ok {
			return
		}

		ctx := context.WithValue(r.Context(), ctxUser, user)
		ctx = context.WithValue(ctx, ctxCSRF, token)
		next(w, r.WithContext(ctx))
	}
}

// ensureCSRF issues a token cookie if missing and verifies it on unsafe
// methods using the double-submit pattern.
func (s *Server) ensureCSRF(w http.ResponseWriter, r *http.Request) (string, bool) {
	var token string
	if c, err := r.Cookie(csrfCookie); err == nil && len(c.Value) >= 32 {
		token = c.Value
	} else {
		token = randomToken()
		http.SetCookie(w, &http.Cookie{
			Name:     csrfCookie,
			Value:    token,
			Path:     "/",
			HttpOnly: false, // the page reads it to set the htmx header
			Secure:   s.cfg.SecureCookies,
			SameSite: http.SameSiteLaxMode,
			MaxAge:   int(s.cfg.SessionTTL.Seconds()),
		})
	}

	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return token, true
	}

	sent := r.Header.Get("X-CSRF-Token")
	if sent == "" {
		if err := r.ParseForm(); err == nil {
			sent = r.PostFormValue("_csrf")
		}
	}
	if subtle.ConstantTimeCompare([]byte(sent), []byte(token)) != 1 {
		s.log.Warn("csrf rejected", "path", r.URL.Path)
		http.Error(w, "Your session expired. Reload the page and try again.", http.StatusForbidden)
		return "", false
	}
	return token, true
}

func randomToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// redirectToLogin sends browsers to the sign-in page and tells htmx to do a
// full-page redirect rather than swapping the login form into a fragment.
func (s *Server) redirectToLogin(w http.ResponseWriter, r *http.Request) {
	target := "/login"
	if r.Method == http.MethodGet && r.URL.Path != "/" {
		target += "?next=" + r.URL.Path
	}
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", target)
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (s *Server) forbidden(w http.ResponseWriter, r *http.Request, user models.User) {
	if r.Header.Get("HX-Request") == "true" {
		s.toast(w, "error", s.tr(r).T("toast.no_permission"))
		w.Header().Set("HX-Reswap", "none")
		w.WriteHeader(http.StatusOK)
		return
	}
	w.WriteHeader(http.StatusForbidden)
	s.renderPage(w, r, "error", map[string]any{
		"Title":   s.tr(r).T("error.not_allowed"),
		"Nav":     "",
		"Code":    http.StatusForbidden,
		"Message": s.tr(r).T("error.role_cannot_open", user.RoleLabel()),
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cfg.SecureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

// securityHeaders applies a strict, self-hosted-only policy. Every asset is
// served from this origin, so nothing external is ever allowed.
func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		// blob: is here for one reason: the product form previews a chosen
		// photograph before uploading it, and URL.createObjectURL hands back a
		// blob: URL. It widens img-src only — a blob can still never be a
		// script, a stylesheet, or a frame — and the blobs in question are
		// minted by this page's own script from a file the operator just picked.
		h.Set("Content-Security-Policy",
			"default-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; "+
				"script-src 'self' 'unsafe-inline'; font-src 'self'; connect-src 'self'; "+
				"form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

// statusWriter captures the response status for the access log.
type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status = code
		w.wrote = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.status = http.StatusOK
		w.wrote = true
	}
	return w.ResponseWriter.Write(b)
}

func (s *Server) logger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/static/") {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		level := slogLevelFor(sw.status)
		s.log.Log(r.Context(), level, "request",
			"method", r.Method, "path", r.URL.Path, "status", sw.status,
			"ms", time.Since(start).Milliseconds())
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("panic", "path", r.URL.Path, "recover", rec, "stack", string(debug.Stack()))
				if r.Header.Get("HX-Request") == "true" {
					s.toast(w, "error", s.tr(r).T("toast.something_went_wrong"))
					w.Header().Set("HX-Reswap", "none")
					w.WriteHeader(http.StatusOK)
					return
				}
				http.Error(w, "Internal server error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}
