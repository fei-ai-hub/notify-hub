package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"notify-hub/internal/auth"
	"notify-hub/internal/config"
	"notify-hub/internal/session"
)

const sessionCookieName = "notify_hub_session"

type sessionResponse struct {
	Username           string `json:"username"`
	CSRFToken          string `json:"csrf_token"`
	ExpiresAt          string `json:"expires_at"`
	MustChangePassword bool   `json:"must_change_password"`
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func (h *Handlers) login(c *gin.Context) {
	if h.sessions == nil || h.credentials == nil {
		respondError(c, http.StatusServiceUnavailable, "auth_not_configured", "password login is not configured")
		return
	}
	if !isJSONContentType(c.GetHeader("Content-Type")) {
		respondError(c, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json")
		return
	}
	var req loginRequest
	if err := decodeStrictJSON(c, &req); err != nil {
		writeBindError(c, err)
		return
	}
	username := strings.TrimSpace(req.Username)
	if username == "" || req.Password == "" {
		respondError(c, http.StatusBadRequest, "invalid_request", "username and password are required")
		return
	}
	if len(username) > 64 {
		respondError(c, http.StatusBadRequest, "invalid_request", "username is too long")
		return
	}

	clientIP := c.ClientIP()
	now := time.Now()
	if h.authFailures.blocked(clientIP, now) {
		c.Header("Retry-After", strconv.Itoa(h.authFailures.retryAfterSeconds()))
		respondError(c, http.StatusTooManyRequests, "too_many_auth_failures", "too many failed authentication attempts")
		return
	}
	// Reject over-long passwords before bcrypt to avoid wasting CPU.
	if len(req.Password) > config.MaxPasswordLength {
		h.authFailures.recordFailure(clientIP, now)
		respondError(c, http.StatusUnauthorized, "unauthorized", "invalid username or password")
		return
	}

	user, err := h.credentials.Authenticate(c.Request.Context(), username, req.Password)
	if err != nil {
		if errors.Is(err, auth.ErrInvalidCredentials) {
			h.authFailures.recordFailure(clientIP, now)
			h.logger.Warn("authentication failed",
				"client_ip", clientIP,
				"path", c.Request.URL.Path,
				"request_id", requestIDFrom(c))
			respondError(c, http.StatusUnauthorized, "unauthorized", "invalid username or password")
			return
		}
		h.logger.Error("authenticate password", "error", err)
		respondError(c, http.StatusInternalServerError, "internal_error", "could not verify credentials")
		return
	}
	h.authFailures.reset(clientIP)

	sess, err := h.sessions.Create(user.Username, user.MustChangePassword)
	if err != nil {
		h.logger.Error("create session", "error", err)
		respondError(c, http.StatusInternalServerError, "internal_error", "could not create session")
		return
	}
	h.setSessionCookie(c, sess)
	h.logger.Info("login succeeded",
		"username", user.Username,
		"client_ip", clientIP,
		"request_id", requestIDFrom(c))
	c.JSON(http.StatusOK, sessionToResponse(sess))
}

func (h *Handlers) sessionInfo(c *gin.Context) {
	sess, ok := h.currentSession(c)
	if !ok {
		h.clearSessionCookie(c)
		respondError(c, http.StatusUnauthorized, "unauthorized", "no active session")
		return
	}
	c.JSON(http.StatusOK, sessionToResponse(sess))
}

// changePassword lets an authenticated browser user replace their password. A
// session flagged as requiring a password change can only call this endpoint
// (plus session info/logout) until the change succeeds.
func (h *Handlers) changePassword(c *gin.Context) {
	if h.sessions == nil || h.credentials == nil {
		respondError(c, http.StatusServiceUnavailable, "auth_not_configured", "password login is not configured")
		return
	}
	sess, ok := h.currentSession(c)
	if !ok {
		h.clearSessionCookie(c)
		respondError(c, http.StatusUnauthorized, "unauthorized", "no active session")
		return
	}
	token := c.GetHeader("X-CSRF-Token")
	if subtle.ConstantTimeCompare([]byte(token), []byte(sess.CSRF)) != 1 {
		respondError(c, http.StatusForbidden, "csrf_invalid", "invalid CSRF token")
		return
	}
	if !isJSONContentType(c.GetHeader("Content-Type")) {
		respondError(c, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json")
		return
	}
	var req changePasswordRequest
	if err := decodeStrictJSON(c, &req); err != nil {
		writeBindError(c, err)
		return
	}

	clientIP := c.ClientIP()
	now := time.Now()
	if h.authFailures.blocked(clientIP, now) {
		c.Header("Retry-After", strconv.Itoa(h.authFailures.retryAfterSeconds()))
		respondError(c, http.StatusTooManyRequests, "too_many_auth_failures", "too many failed authentication attempts")
		return
	}
	if len(req.CurrentPassword) > config.MaxPasswordLength {
		h.authFailures.recordFailure(clientIP, now)
		respondError(c, http.StatusBadRequest, "invalid_password", "current password is incorrect")
		return
	}

	user, err := h.credentials.ChangePassword(c.Request.Context(), sess.Username, req.CurrentPassword, req.NewPassword)
	if err != nil {
		var validation *auth.ValidationError
		if errors.As(err, &validation) {
			respondError(c, http.StatusBadRequest, validation.Code, validation.Message)
			return
		}
		if errors.Is(err, auth.ErrInvalidCredentials) {
			h.authFailures.recordFailure(clientIP, now)
			h.logger.Warn("password change failed",
				"username", sess.Username,
				"client_ip", clientIP,
				"path", c.Request.URL.Path,
				"request_id", requestIDFrom(c))
			respondError(c, http.StatusBadRequest, "invalid_password", "current password is incorrect")
			return
		}
		h.logger.Error("change password", "error", err)
		respondError(c, http.StatusInternalServerError, "internal_error", "could not change password")
		return
	}
	h.authFailures.reset(clientIP)

	// Invalidate every browser session for this user, including other browsers
	// authenticated with the old password, then issue a fresh session.
	h.sessions.DeleteByUsername(user.Username)
	newSession, err := h.sessions.Create(user.Username, false)
	if err != nil {
		h.logger.Error("create session after password change", "error", err)
		h.clearSessionCookie(c)
		respondError(c, http.StatusInternalServerError, "internal_error", "password changed; please log in again")
		return
	}
	h.setSessionCookie(c, newSession)
	h.logger.Info("password changed",
		"username", user.Username,
		"request_id", requestIDFrom(c))
	c.JSON(http.StatusOK, sessionToResponse(newSession))
}

func (h *Handlers) logout(c *gin.Context) {
	if cookie, err := c.Cookie(sessionCookieName); err == nil && h.sessions != nil {
		if sess, ok := h.sessions.Get(cookie); ok {
			token := c.GetHeader("X-CSRF-Token")
			if subtle.ConstantTimeCompare([]byte(token), []byte(sess.CSRF)) != 1 {
				respondError(c, http.StatusForbidden, "csrf_invalid", "invalid CSRF token")
				return
			}
			h.sessions.Delete(cookie)
		}
	}
	h.clearSessionCookie(c)
	c.Status(http.StatusNoContent)
}

func sessionToResponse(sess *session.Session) sessionResponse {
	return sessionResponse{
		Username:           sess.Username,
		CSRFToken:          sess.CSRF,
		ExpiresAt:          sess.ExpiresAt.Format(time.RFC3339),
		MustChangePassword: sess.MustChangePassword,
	}
}

func (h *Handlers) currentSession(c *gin.Context) (*session.Session, bool) {
	if h.sessions == nil {
		return nil, false
	}
	cookie, err := c.Cookie(sessionCookieName)
	if err != nil {
		return nil, false
	}
	return h.sessions.Get(cookie)
}

func (h *Handlers) setSessionCookie(c *gin.Context, sess *session.Session) {
	maxAge := int(time.Until(sess.ExpiresAt).Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     sessionCookieName,
		Value:    sess.ID,
		Path:     "/",
		HttpOnly: true,
		Secure:   h.requestIsHTTPS(c),
		SameSite: http.SameSiteStrictMode,
		Expires:  sess.ExpiresAt,
		MaxAge:   maxAge,
	})
}

func (h *Handlers) clearSessionCookie(c *gin.Context) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   h.requestIsHTTPS(c),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
	})
}

func isJSONContentType(value string) bool {
	mediaType, _, err := mime.ParseMediaType(value)
	return err == nil && strings.EqualFold(mediaType, "application/json")
}

// decodeStrictJSON rejects unknown fields and trailing JSON values. Login and
// password change are unauthenticated/CSRF-sensitive JSON endpoints, so they
// should not accept loosely shaped bodies.
func decodeStrictJSON(c *gin.Context, dst any) error {
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("request body must contain a single JSON object")
		}
		return err
	}
	return nil
}

func (h *Handlers) requestIsHTTPS(c *gin.Context) bool {
	if c.Request.TLS != nil {
		return true
	}
	if !h.trustProxy {
		return false
	}
	remote := c.Request.RemoteAddr
	if host, _, err := net.SplitHostPort(remote); err == nil {
		remote = host
	}
	if !isTrustedProxy(remote, h.trustedProxies) {
		return false
	}
	value := c.GetHeader("X-Forwarded-Proto")
	if comma := strings.IndexByte(value, ','); comma >= 0 {
		value = value[:comma]
	}
	return strings.EqualFold(strings.TrimSpace(value), "https")
}

// isTrustedProxy reports whether the immediate peer is one of the configured
// reverse proxies.
func isTrustedProxy(remote string, proxies []string) bool {
	ip := net.ParseIP(strings.TrimSpace(remote))
	if ip == nil {
		return false
	}
	for _, entry := range proxies {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "/") {
			if _, network, err := net.ParseCIDR(entry); err == nil && network.Contains(ip) {
				return true
			}
			continue
		}
		if proxyIP := net.ParseIP(entry); proxyIP != nil && proxyIP.Equal(ip) {
			return true
		}
	}
	return false
}
