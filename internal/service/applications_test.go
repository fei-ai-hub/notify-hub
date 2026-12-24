package service_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"notify-hub/internal/model"
	"notify-hub/internal/service"
	"notify-hub/internal/store"
)

func TestApplicationLifecycle(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	ctx := t.Context()

	created, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: " 支付系统 "})
	if err != nil {
		t.Fatalf("CreateApplication() error = %v", err)
	}
	if created.ID == "" || created.Name != "支付系统" || created.CreatedAt.IsZero() || created.UpdatedAt.IsZero() {
		t.Fatalf("created application = %+v", created)
	}
	if _, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "支付系统"}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate application name error = %v, want store.ErrConflict", err)
	}
	for _, name := range []string{"", "   ", strings.Repeat("a", 101)} {
		if _, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: name}); !errors.Is(err, service.ErrInvalidInput) {
			t.Fatalf("CreateApplication(%q) error = %v, want ErrInvalidInput", name, err)
		}
	}

	got, err := svc.GetApplication(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetApplication() error = %v", err)
	}
	if got.ID != created.ID || got.Name != "支付系统" {
		t.Fatalf("GetApplication() = %+v", got)
	}
	if _, err := svc.GetApplication(ctx, "missing"); !errors.Is(err, service.ErrApplicationNotFound) {
		t.Fatalf("GetApplication(missing) error = %v, want ErrApplicationNotFound", err)
	}

	second, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "告警系统"})
	if err != nil {
		t.Fatalf("CreateApplication(second) error = %v", err)
	}
	items, err := svc.ListApplications(ctx)
	if err != nil || len(items) != 2 || items[0].ID != second.ID || items[1].ID != created.ID {
		t.Fatalf("ListApplications() = %+v, err = %v", items, err)
	}

	time.Sleep(time.Millisecond)
	renamed, err := svc.RenameApplication(ctx, created.ID, service.ApplicationInput{Name: " 支付系统-新 "})
	if err != nil {
		t.Fatalf("RenameApplication() error = %v", err)
	}
	if renamed.Name != "支付系统-新" || !renamed.UpdatedAt.After(created.UpdatedAt) {
		t.Fatalf("renamed application = %+v, created = %+v", renamed, created)
	}
	if _, err := svc.RenameApplication(ctx, "missing", service.ApplicationInput{Name: "不存在"}); !errors.Is(err, service.ErrApplicationNotFound) {
		t.Fatalf("RenameApplication(missing) error = %v, want ErrApplicationNotFound", err)
	}
	if _, err := svc.RenameApplication(ctx, created.ID, service.ApplicationInput{Name: "告警系统"}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("RenameApplication(conflict) error = %v, want store.ErrConflict", err)
	}
	if _, err := svc.RenameApplication(ctx, created.ID, service.ApplicationInput{Name: " "}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("RenameApplication(invalid name) error = %v, want ErrInvalidInput", err)
	}
}

func TestSendKeyApplicationValidation(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	ctx := t.Context()

	for _, appID := range []string{"", "   "} {
		if _, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{Name: "missing-app", ApplicationID: appID}); !errors.Is(err, service.ErrInvalidInput) {
			t.Fatalf("CreateSendKey(application_id=%q) error = %v, want ErrInvalidInput", appID, err)
		}
	}
	if _, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{Name: "unknown-app", ApplicationID: "missing"}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("CreateSendKey(unknown app) error = %v, want ErrInvalidInput", err)
	}

	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "支付系统"})
	if err != nil {
		t.Fatalf("CreateApplication() error = %v", err)
	}
	channel := createTestChannel(t, svc, "log", json.RawMessage(`{"level":"info"}`))
	route := createTestRoute(t, svc, app.ID, "alerts", routeChannel(channel.ID, model.SeverityInfo))
	created, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{Name: "primary", ApplicationID: app.ID, RouteID: route.ID})
	if err != nil {
		t.Fatalf("CreateSendKey() error = %v", err)
	}
	if created.ApplicationID != app.ID || created.ApplicationName != "支付系统" || created.RouteID != route.ID {
		t.Fatalf("created send key application/route = %q/%q/%q, want %q/支付系统/%q", created.ApplicationID, created.ApplicationName, created.RouteID, app.ID, route.ID)
	}
}

func TestApplicationUpdatesAndDisable(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	ctx := t.Context()

	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "支付系统"})
	if err != nil {
		t.Fatalf("CreateApplication() error = %v", err)
	}
	if !app.Enabled {
		t.Fatalf("created application Enabled = false, want true")
	}
	time.Sleep(time.Millisecond)
	renamedOnly := " 支付系统-新 "
	updated, err := svc.UpdateApplication(ctx, app.ID, service.ApplicationUpdate{Name: &renamedOnly})
	if err != nil {
		t.Fatalf("UpdateApplication(name) error = %v", err)
	}
	if updated.Name != "支付系统-新" || !updated.Enabled || !updated.UpdatedAt.After(app.UpdatedAt) {
		t.Fatalf("updated application (name) = %+v", updated)
	}
	disabled := false
	updated, err = svc.UpdateApplication(ctx, app.ID, service.ApplicationUpdate{Enabled: &disabled})
	if err != nil {
		t.Fatalf("UpdateApplication(disable) error = %v", err)
	}
	if updated.Enabled || updated.Name != "支付系统-新" {
		t.Fatalf("updated application (disable) = %+v", updated)
	}
	enabled := true
	finalName := " 支付系统-最终 "
	updated, err = svc.UpdateApplication(ctx, app.ID, service.ApplicationUpdate{Name: &finalName, Enabled: &enabled})
	if err != nil {
		t.Fatalf("UpdateApplication(both) error = %v", err)
	}
	if !updated.Enabled || updated.Name != "支付系统-最终" {
		t.Fatalf("updated application (both) = %+v", updated)
	}
	if _, err := svc.UpdateApplication(ctx, app.ID, service.ApplicationUpdate{}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("UpdateApplication(empty) error = %v, want ErrInvalidInput", err)
	}
	emptyName := "   "
	if _, err := svc.UpdateApplication(ctx, app.ID, service.ApplicationUpdate{Name: &emptyName}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("UpdateApplication(empty name) error = %v, want ErrInvalidInput", err)
	}
	if _, err := svc.UpdateApplication(ctx, "missing", service.ApplicationUpdate{Enabled: &enabled}); !errors.Is(err, service.ErrApplicationNotFound) {
		t.Fatalf("UpdateApplication(missing) error = %v, want ErrApplicationNotFound", err)
	}
	if _, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "告警系统"}); err != nil {
		t.Fatalf("CreateApplication(second) error = %v", err)
	}
	conflictName := "告警系统"
	if _, err := svc.UpdateApplication(ctx, app.ID, service.ApplicationUpdate{Name: &conflictName}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("UpdateApplication(conflict) error = %v, want store.ErrConflict", err)
	}
}

func TestSendKeyUnderDisabledApplication(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	ctx := t.Context()

	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "支付系统"})
	if err != nil {
		t.Fatalf("CreateApplication() error = %v", err)
	}
	channel := createTestChannel(t, svc, "log", json.RawMessage(`{"level":"info"}`))
	route := createTestRoute(t, svc, app.ID, "alerts", routeChannel(channel.ID, model.SeverityInfo))
	created, secret, err := svc.CreateSendKey(ctx, service.SendKeyInput{Name: "primary", ApplicationID: app.ID, RouteID: route.ID})
	if err != nil {
		t.Fatalf("CreateSendKey() error = %v", err)
	}
	sum := sha256.Sum256([]byte(secret))
	hash := hex.EncodeToString(sum[:])
	if _, err := svc.FindSendKeyByHash(ctx, hash); err != nil {
		t.Fatalf("FindSendKeyByHash(enabled app) error = %v", err)
	}
	disabled := false
	if _, err := svc.UpdateApplication(ctx, app.ID, service.ApplicationUpdate{Enabled: &disabled}); err != nil {
		t.Fatalf("UpdateApplication(disable) error = %v", err)
	}
	if _, err := svc.FindSendKeyByHash(ctx, hash); !errors.Is(err, service.ErrSendKeyNotFound) {
		t.Fatalf("FindSendKeyByHash(disabled app) error = %v, want ErrSendKeyNotFound", err)
	}
	if _, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{Name: "blocked", ApplicationID: app.ID, RouteID: route.ID}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("CreateSendKey(disabled app) error = %v, want ErrInvalidInput", err)
	}
	enabled := true
	if _, err := svc.UpdateApplication(ctx, app.ID, service.ApplicationUpdate{Enabled: &enabled}); err != nil {
		t.Fatalf("UpdateApplication(enable) error = %v", err)
	}
	if got, err := svc.FindSendKeyByHash(ctx, hash); err != nil || got.ID != created.ID {
		t.Fatalf("FindSendKeyByHash(re-enabled) = %+v, %v", got, err)
	}
}
