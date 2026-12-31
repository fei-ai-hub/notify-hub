package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"notify-hub/internal/model"
	"notify-hub/internal/session"
)

func TestAdminPrincipalContextIdentifiesCredential(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	secret := "principal-test-admin-key"
	sum := sha256.Sum256([]byte(secret))
	hash := hex.EncodeToString(sum[:])
	adminKey := &model.AdminKey{ID: "admin-key-1", KeyHash: hash}
	lookupAdmin := func(_ context.Context, candidate string) (*model.AdminKey, error) {
		if candidate == hash {
			return adminKey, nil
		}
		return nil, nil
	}
	sessions := session.NewManager()
	sess, err := sessions.Create("admin", false)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	router := gin.New()
	router.Use(authMiddleware(false, sessions, newAuthFailureLimiter(0), lookupAdmin, nil, logger))
	router.GET("/principal", func(c *gin.Context) {
		c.String(http.StatusOK, adminPrincipalFrom(c))
	})

	req := httptest.NewRequest(http.MethodGet, "/principal", nil)
	req.Header.Set("X-API-Key", secret)
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK || resp.Body.String() != "admin-key:admin-key-1" {
		t.Fatalf("admin key principal = %d %q", resp.Code, resp.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/principal", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess.ID})
	resp = httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK || resp.Body.String() != "session:"+sess.ID {
		t.Fatalf("session principal = %d %q", resp.Code, resp.Body.String())
	}

	sess2, err := sessions.Create("admin", false)
	if err != nil {
		t.Fatalf("create second session: %v", err)
	}
	if sess2.ID == sess.ID {
		t.Fatal("distinct sessions reused an ID")
	}
}
