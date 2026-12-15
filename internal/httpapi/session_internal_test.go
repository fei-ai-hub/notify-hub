package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestRequestIsHTTPSOnlyTrustsConfiguredProxy(t *testing.T) {
	gin.SetMode(gin.TestMode)

	newContext := func(proto string) *gin.Context {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "192.0.2.10:1234"
		if proto != "" {
			req.Header.Set("X-Forwarded-Proto", proto)
		}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = req
		return c
	}

	handler := &Handlers{}
	if handler.requestIsHTTPS(newContext("https")) {
		t.Fatal("untrusted proxy header was trusted")
	}
	handler.trustProxy = true
	handler.trustedProxies = []string{"192.0.2.0/24"}
	if !handler.requestIsHTTPS(newContext("https")) {
		t.Fatal("trusted proxy HTTPS header was ignored")
	}
	if handler.requestIsHTTPS(newContext("http")) {
		t.Fatal("plain HTTP forwarded proto reported as HTTPS")
	}
}
