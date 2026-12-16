package service_test

import (
	"errors"
	"strings"
	"testing"
	"time"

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
	created, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{Name: "primary", ApplicationID: app.ID})
	if err != nil {
		t.Fatalf("CreateSendKey() error = %v", err)
	}
	if created.ApplicationID != app.ID || created.ApplicationName != "支付系统" {
		t.Fatalf("created send key application = %q/%q, want %q/支付系统", created.ApplicationID, created.ApplicationName, app.ID)
	}
}
