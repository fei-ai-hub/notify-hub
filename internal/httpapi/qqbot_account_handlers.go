package httpapi

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"notify-hub/internal/channel"
	"notify-hub/internal/model"
	"notify-hub/internal/service"
)

type qqBotAccountView struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	AppID        string    `json:"app_id"`
	ClientSecret string    `json:"client_secret"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

func newQQBotAccountView(account *model.QQBotAccount) qqBotAccountView {
	return qqBotAccountView{
		ID:           account.ID,
		Name:         account.Name,
		AppID:        account.AppID,
		ClientSecret: channel.RedactedValue,
		CreatedAt:    account.CreatedAt,
		UpdatedAt:    account.UpdatedAt,
	}
}

func (h *Handlers) listQQBotAccounts(c *gin.Context) {
	accounts, err := h.service.ListQQBotAccounts(c.Request.Context())
	if err != nil {
		h.serviceError(c, err)
		return
	}
	items := make([]qqBotAccountView, 0, len(accounts))
	for i := range accounts {
		items = append(items, newQQBotAccountView(&accounts[i]))
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h *Handlers) getQQBotAccount(c *gin.Context) {
	account, err := h.service.GetQQBotAccount(c.Request.Context(), c.Param("id"))
	if err != nil {
		h.serviceError(c, err)
		return
	}
	c.JSON(http.StatusOK, newQQBotAccountView(account))
}

func (h *Handlers) createQQBotAccount(c *gin.Context) {
	var req struct {
		Name          string `json:"name"`
		AppID         string `json:"app_id"`
		ClientSecret  string `json:"client_secret"`
		BindSessionID string `json:"bind_session_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBindError(c, err)
		return
	}
	created, err := h.service.CreateQQBotAccount(c.Request.Context(), service.QQBotAccountInput{
		Name:          req.Name,
		AppID:         req.AppID,
		ClientSecret:  req.ClientSecret,
		BindSessionID: req.BindSessionID,
		Principal:     adminPrincipalFrom(c),
	})
	if err != nil {
		h.serviceError(c, err)
		return
	}
	h.auditQQBotAccount(c, "create", created.ID, created.Name)
	c.Header("Location", "/api/v1/qqbot-accounts/"+created.ID)
	c.JSON(http.StatusCreated, newQQBotAccountView(created))
}

func (h *Handlers) updateQQBotAccount(c *gin.Context) {
	var req struct {
		Name          *string         `json:"name"`
		ClientSecret  *string         `json:"client_secret"`
		BindSessionID *string         `json:"bind_session_id"`
		AppID         json.RawMessage `json:"app_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBindError(c, err)
		return
	}
	if len(req.AppID) > 0 {
		badRequest(c, "app_id is immutable and cannot be updated")
		return
	}
	updated, err := h.service.UpdateQQBotAccount(c.Request.Context(), c.Param("id"), service.QQBotAccountPatch{
		Name:          req.Name,
		ClientSecret:  req.ClientSecret,
		BindSessionID: req.BindSessionID,
		Principal:     adminPrincipalFrom(c),
	})
	if err != nil {
		h.serviceError(c, err)
		return
	}
	h.auditQQBotAccount(c, "update", updated.ID, updated.Name)
	c.JSON(http.StatusOK, newQQBotAccountView(updated))
}

func (h *Handlers) deleteQQBotAccount(c *gin.Context) {
	id := c.Param("id")
	if err := h.service.DeleteQQBotAccount(c.Request.Context(), id); err != nil {
		h.serviceError(c, err)
		return
	}
	h.auditQQBotAccount(c, "delete", id, "")
	c.Status(http.StatusNoContent)
}

func (h *Handlers) auditQQBotAccount(c *gin.Context, action, id, name string) {
	h.logger.Info("qq bot account audit",
		"action", action,
		"qq_bot_account_id", id,
		"qq_bot_account_name", name,
		"client_ip", c.ClientIP(),
		"request_id", requestIDFrom(c))
}
