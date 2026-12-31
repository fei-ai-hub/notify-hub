package httpapi

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

type qqBotObservedTargetView struct {
	ID         string    `json:"id"`
	LastSeenAt time.Time `json:"last_seen_at"`
}

type qqBotObservedTargetsView struct {
	Groups []qqBotObservedTargetView `json:"groups"`
	C2C    []qqBotObservedTargetView `json:"c2c"`
}

func (h *Handlers) getQQBotChannelTargets(c *gin.Context) {
	targets, err := h.service.GetQQBotChannelTargets(c.Request.Context(), c.Param("id"))
	if err != nil {
		h.serviceError(c, err)
		return
	}
	response := qqBotObservedTargetsView{
		Groups: make([]qqBotObservedTargetView, 0, len(targets.Groups)),
		C2C:    make([]qqBotObservedTargetView, 0, len(targets.C2C)),
	}
	for _, item := range targets.Groups {
		response.Groups = append(response.Groups, qqBotObservedTargetView{ID: item.ID, LastSeenAt: item.LastSeenAt})
	}
	for _, item := range targets.C2C {
		response.C2C = append(response.C2C, qqBotObservedTargetView{ID: item.ID, LastSeenAt: item.LastSeenAt})
	}
	c.JSON(http.StatusOK, response)
}

func (h *Handlers) getQQBotChannelStatus(c *gin.Context) {
	status, err := h.service.GetQQBotChannelStatus(c.Request.Context(), c.Param("id"))
	if err != nil {
		h.serviceError(c, err)
		return
	}
	c.JSON(http.StatusOK, status)
}
