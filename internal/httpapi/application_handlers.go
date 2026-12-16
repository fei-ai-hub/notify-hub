package httpapi

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"notify-hub/internal/model"
	"notify-hub/internal/service"
)

type applicationView struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func newApplicationView(value *model.Application) applicationView {
	return applicationView{
		ID:        value.ID,
		Name:      value.Name,
		CreatedAt: value.CreatedAt,
		UpdatedAt: value.UpdatedAt,
	}
}

func (h *Handlers) listApplications(c *gin.Context) {
	applications, err := h.service.ListApplications(c.Request.Context())
	if err != nil {
		h.serviceError(c, err)
		return
	}
	items := make([]applicationView, 0, len(applications))
	for i := range applications {
		items = append(items, newApplicationView(&applications[i]))
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h *Handlers) getApplication(c *gin.Context) {
	application, err := h.service.GetApplication(c.Request.Context(), c.Param("id"))
	if err != nil {
		h.serviceError(c, err)
		return
	}
	c.JSON(http.StatusOK, newApplicationView(application))
}

func (h *Handlers) createApplication(c *gin.Context) {
	var req struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBindError(c, err)
		return
	}
	created, err := h.service.CreateApplication(c.Request.Context(), service.ApplicationInput{Name: req.Name})
	if err != nil {
		h.serviceError(c, err)
		return
	}
	h.auditApplication(c, "create", created.ID, created.Name)
	c.JSON(http.StatusCreated, newApplicationView(created))
}

func (h *Handlers) renameApplication(c *gin.Context) {
	var req struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBindError(c, err)
		return
	}
	updated, err := h.service.RenameApplication(c.Request.Context(), c.Param("id"), service.ApplicationInput{Name: req.Name})
	if err != nil {
		h.serviceError(c, err)
		return
	}
	h.auditApplication(c, "rename", updated.ID, updated.Name)
	c.JSON(http.StatusOK, newApplicationView(updated))
}

func (h *Handlers) auditApplication(c *gin.Context, action, id, name string) {
	h.logger.Info("application audit",
		"action", action,
		"application_id", id,
		"application_name", name,
		"client_ip", c.ClientIP(),
		"request_id", requestIDFrom(c))
}
