package server

import (
	"context"
	"net/http"
	"strings"

	"github.com/channyeintun/pos/internal/models"
)

// public runs the CSRF handshake for pages that do not need a signed-in user.
func (s *Server) public(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := s.ensureCSRF(w, r)
		if !ok {
			return
		}
		ctx := context.WithValue(r.Context(), ctxCSRF, token)
		next(w, r.WithContext(ctx))
	}
}

func (s *Server) getLogin(w http.ResponseWriter, r *http.Request) {
	// An already-valid session goes straight through.
	if c, err := r.Cookie(sessionCookie); err == nil {
		if _, err := s.store.SessionUser(r.Context(), c.Value); err == nil {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
	}

	staff, err := s.store.Users(r.Context(), false)
	if err != nil {
		s.log.Error("load staff for login", "error", err)
	}
	var withPIN []models.User
	for _, u := range staff {
		if u.HasPIN {
			withPIN = append(withPIN, u)
		}
	}

	settings, _ := s.store.Settings(r.Context())
	data := map[string]any{
		"Title":    s.tr(r).T("common.sign_in"),
		"Settings": settings,
		"CSRF":     csrfToken(r),
		"Staff":    withPIN,
		"Next":     queryString(r, "next"),
		"Mode":     queryString(r, "mode"),
	}
	if err := s.render.Page(w, http.StatusOK, "login", data); err != nil {
		s.log.Error("render login", "error", err)
		http.Error(w, "Template error", http.StatusInternalServerError)
	}
}

func (s *Server) postLogin(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.loginError(w, r, "That form could not be read.")
		return
	}
	username := formString(r, "username")
	password := r.PostFormValue("password")

	user, err := s.store.AuthenticatePassword(r.Context(), username, password)
	if err != nil {
		s.loginError(w, r, "Wrong username or password.")
		return
	}
	s.completeLogin(w, r, user)
}

func (s *Server) postLoginPIN(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.loginError(w, r, "That form could not be read.")
		return
	}
	pin := strings.TrimSpace(r.PostFormValue("pin"))
	if pin == "" {
		s.loginError(w, r, "Enter your PIN.")
		return
	}
	user, err := s.store.AuthenticatePIN(r.Context(), pin)
	if err != nil {
		s.loginError(w, r, "That PIN was not recognised.")
		return
	}
	s.completeLogin(w, r, user)
}

func (s *Server) completeLogin(w http.ResponseWriter, r *http.Request, user models.User) {
	token, err := s.store.CreateSession(r.Context(), user.ID, s.cfg.SessionTTL)
	if err != nil {
		s.log.Error("create session", "error", err)
		s.loginError(w, r, "Could not start a session. Please try again.")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cfg.SecureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(s.cfg.SessionTTL.Seconds()),
	})
	s.store.Audit(r.Context(), user.ID, "sign in", "user", user.ID, user.Name+" signed in")

	next := formString(r, "next")
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") {
		next = "/register"
		if user.IsManager() {
			next = "/"
		}
	}
	if isHTMX(r) {
		w.Header().Set("HX-Redirect", next)
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// loginError re-renders just the message area so the PIN pad keeps its state.
func (s *Server) loginError(w http.ResponseWriter, r *http.Request, message string) {
	settings, _ := s.store.Settings(r.Context())
	data := map[string]any{
		"Settings": settings,
		"CSRF":     csrfToken(r),
		"Error":    message,
	}
	if isHTMX(r) {
		w.Header().Set("HX-Retarget", "#login-error")
		w.Header().Set("HX-Reswap", "outerHTML")
		if err := s.render.Fragment(w, http.StatusOK, "login", "login_error", data); err != nil {
			s.log.Error("render login error", "error", err)
		}
		return
	}
	staff, _ := s.store.Users(r.Context(), false)
	var withPIN []models.User
	for _, u := range staff {
		if u.HasPIN {
			withPIN = append(withPIN, u)
		}
	}
	data["Title"] = s.tr(r).T("common.sign_in")
	data["Staff"] = withPIN
	data["Next"] = formString(r, "next")
	w.WriteHeader(http.StatusUnauthorized)
	if err := s.render.Page(w, http.StatusUnauthorized, "login", data); err != nil {
		s.log.Error("render login", "error", err)
	}
}

func (s *Server) postLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if err := s.store.DeleteSession(r.Context(), c.Value); err != nil {
			s.log.Warn("delete session", "error", err)
		}
	}
	s.clearSessionCookie(w)
	if isHTMX(r) {
		w.Header().Set("HX-Redirect", "/login")
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
