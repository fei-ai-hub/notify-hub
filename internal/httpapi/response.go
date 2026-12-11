package httpapi

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
)

func respondError(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, gin.H{
		"error": gin.H{
			"code":    code,
			"message": message,
		},
	})
}

func badRequest(c *gin.Context, message string) {
	respondError(c, http.StatusBadRequest, "invalid_request", message)
}

func writeBindError(c *gin.Context, err error) {
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		respondError(c, http.StatusRequestEntityTooLarge, "payload_too_large", "request body is too large")
		return
	}
	badRequest(c, "invalid JSON body: "+err.Error())
}
