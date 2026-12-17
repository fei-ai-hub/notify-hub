package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"notify-hub/internal/model"
)

func TestApplicationStoreLifecycle(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	app := &model.Application{
		ID:        "app_1",
		Name:      "支付系统",
		Enabled:   true,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := st.CreateApplication(ctx, app); err != nil {
		t.Fatalf("CreateApplication() error = %v", err)
	}
	duplicate := *app
	duplicate.ID = "app_2"
	if err := st.CreateApplication(ctx, &duplicate); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateApplication(duplicate name) error = %v, want ErrConflict", err)
	}

	found, err := st.GetApplication(ctx, "app_1")
	if err != nil {
		t.Fatalf("GetApplication() error = %v", err)
	}
	if found.ID != "app_1" || found.Name != "支付系统" || !found.Enabled || !found.CreatedAt.Equal(now) || !found.UpdatedAt.Equal(now) {
		t.Fatalf("GetApplication() = %+v", found)
	}
	if _, err := st.GetApplication(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetApplication(missing) error = %v, want ErrNotFound", err)
	}

	other := &model.Application{
		ID:        "app_0",
		Name:      "告警系统",
		Enabled:   true,
		CreatedAt: now.Add(-time.Minute),
		UpdatedAt: now.Add(-time.Minute),
	}
	if err := st.CreateApplication(ctx, other); err != nil {
		t.Fatalf("CreateApplication(other) error = %v", err)
	}
	items, err := st.ListApplications(ctx)
	if err != nil {
		t.Fatalf("ListApplications() error = %v", err)
	}
	if len(items) != 2 || items[0].ID != "app_0" || items[1].ID != "app_1" {
		t.Fatalf("ListApplications() = %+v, want ordered by name", items)
	}

	updatedAt := now.Add(time.Hour)
	app.Name = "支付系统-新"
	app.Enabled = false
	app.UpdatedAt = updatedAt
	if err := st.UpdateApplication(ctx, app); err != nil {
		t.Fatalf("UpdateApplication() error = %v", err)
	}
	renamed, err := st.GetApplication(ctx, "app_1")
	if err != nil {
		t.Fatalf("GetApplication(renamed) error = %v", err)
	}
	if renamed.Name != "支付系统-新" || renamed.Enabled || !renamed.UpdatedAt.Equal(updatedAt) {
		t.Fatalf("renamed application = %+v", renamed)
	}

	conflict := *app
	conflict.Name = "告警系统"
	if err := st.UpdateApplication(ctx, &conflict); !errors.Is(err, ErrConflict) {
		t.Fatalf("UpdateApplication(conflict) error = %v, want ErrConflict", err)
	}
	missing := *app
	missing.ID = "missing"
	if err := st.UpdateApplication(ctx, &missing); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateApplication(missing) error = %v, want ErrNotFound", err)
	}
}
