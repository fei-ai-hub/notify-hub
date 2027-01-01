package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"notify-hub/internal/model"
)

func TestRouteStoreLifecycle(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	for _, app := range []*model.Application{
		{ID: "app_a", Name: "A 应用", Enabled: true, CreatedAt: now, UpdatedAt: now},
		{ID: "app_b", Name: "B 应用", Enabled: true, CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.CreateApplication(ctx, app); err != nil {
			t.Fatalf("CreateApplication(%s): %v", app.ID, err)
		}
	}
	for _, ch := range []*model.Channel{
		{ID: "ch_log", Name: "log", Type: model.ChannelTypeLog, Enabled: true, Config: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now},
		{ID: "ch_im", Name: "im", Type: model.ChannelTypeIMPushBridge, Enabled: false, Config: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.CreateChannel(ctx, ch); err != nil {
			t.Fatalf("CreateChannel(%s): %v", ch.ID, err)
		}
	}

	route := &model.SendRoute{
		ID: "route_a", ApplicationID: "app_a", Name: "payment-alerts", Enabled: true,
		Channels: []model.RouteChannel{
			{ChannelID: "ch_log", MinSeverity: model.SeverityInfo},
			{ChannelID: "ch_im", MinSeverity: model.SeverityWarning},
		},
		CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateRoute(ctx, route); err != nil {
		t.Fatalf("CreateRoute() error = %v", err)
	}
	duplicate := *route
	duplicate.ID = "route_dup"
	if err := st.CreateRoute(ctx, &duplicate); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateRoute(duplicate name) error = %v, want ErrConflict", err)
	}
	otherApp := *route
	otherApp.ID = "route_b"
	otherApp.ApplicationID = "app_b"
	if err := st.CreateRoute(ctx, &otherApp); err != nil {
		t.Fatalf("CreateRoute(same name other app) error = %v", err)
	}

	got, err := st.GetRoute(ctx, "route_a")
	if err != nil {
		t.Fatalf("GetRoute() error = %v", err)
	}
	if got.ID != "route_a" || got.ApplicationID != "app_a" || got.ApplicationName != "A 应用" ||
		got.Name != "payment-alerts" || !got.Enabled || !got.CreatedAt.Equal(now) || !got.UpdatedAt.Equal(now) {
		t.Fatalf("GetRoute() = %+v", got)
	}
	if len(got.Channels) != 2 {
		t.Fatalf("route channels = %+v, want 2", got.Channels)
	}
	if got.Channels[0].ChannelID != "ch_im" || got.Channels[0].ChannelName != "im" ||
		got.Channels[0].ChannelType != model.ChannelTypeIMPushBridge || got.Channels[0].ChannelEnabled ||
		got.Channels[0].MinSeverity != model.SeverityWarning {
		t.Fatalf("disabled route channel = %+v", got.Channels[0])
	}
	if got.Channels[1].ChannelID != "ch_log" || !got.Channels[1].ChannelEnabled ||
		got.Channels[1].MinSeverity != model.SeverityInfo {
		t.Fatalf("enabled route channel = %+v", got.Channels[1])
	}
	if _, err := st.GetRoute(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetRoute(missing) error = %v, want ErrNotFound", err)
	}

	all, err := st.ListRoutes(ctx, "")
	if err != nil {
		t.Fatalf("ListRoutes() error = %v", err)
	}
	if len(all) != 2 || all[0].ID != "route_a" || all[1].ID != "route_b" {
		t.Fatalf("ListRoutes() = %+v", all)
	}
	onlyB, err := st.ListRoutes(ctx, "app_b")
	if err != nil || len(onlyB) != 1 || onlyB[0].ID != "route_b" || len(onlyB[0].Channels) != 2 {
		t.Fatalf("ListRoutes(app_b) = %+v, %v", onlyB, err)
	}

	updatedAt := now.Add(time.Minute)
	got.Name = "payments"
	got.Enabled = false
	got.UpdatedAt = updatedAt
	if err := st.UpdateRoute(ctx, got, false); err != nil {
		t.Fatalf("UpdateRoute(metadata) error = %v", err)
	}
	afterMeta, err := st.GetRoute(ctx, got.ID)
	if err != nil {
		t.Fatalf("GetRoute(after metadata) error = %v", err)
	}
	if afterMeta.Name != "payments" || afterMeta.Enabled || !afterMeta.UpdatedAt.Equal(updatedAt) || len(afterMeta.Channels) != 2 {
		t.Fatalf("route after metadata update = %+v", afterMeta)
	}
	afterMeta.Channels = []model.RouteChannel{{ChannelID: "ch_log", MinSeverity: model.SeverityCritical}}
	afterMeta.UpdatedAt = updatedAt.Add(time.Minute)
	if err := st.UpdateRoute(ctx, afterMeta, true); err != nil {
		t.Fatalf("UpdateRoute(channels) error = %v", err)
	}
	afterChannels, err := st.GetRoute(ctx, got.ID)
	if err != nil {
		t.Fatalf("GetRoute(after channels) error = %v", err)
	}
	if len(afterChannels.Channels) != 1 || afterChannels.Channels[0].ChannelID != "ch_log" ||
		afterChannels.Channels[0].MinSeverity != model.SeverityCritical {
		t.Fatalf("route channels after replacement = %+v", afterChannels.Channels)
	}

	inUse, err := st.RouteChannelInUse(ctx, "ch_log")
	if err != nil || !inUse {
		t.Fatalf("RouteChannelInUse(ch_log) = %v, %v, want true", inUse, err)
	}
	inUse, err = st.RouteChannelInUse(ctx, "ch_missing")
	if err != nil || inUse {
		t.Fatalf("RouteChannelInUse(ch_missing) = %v, %v, want false", inUse, err)
	}

	if err := st.UpdateRoute(ctx, &model.SendRoute{ID: "missing"}, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateRoute(missing) error = %v, want ErrNotFound", err)
	}
}

func TestNotificationRouteScopeSkippedRoundTrip(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	for _, app := range []*model.Application{
		{ID: "app_a", Name: "A 应用", Enabled: true, CreatedAt: now, UpdatedAt: now},
		{ID: "app_b", Name: "B 应用", Enabled: true, CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.CreateApplication(ctx, app); err != nil {
			t.Fatalf("CreateApplication(%s): %v", app.ID, err)
		}
	}
	for _, route := range []*model.SendRoute{
		{ID: "route_1", ApplicationID: "app_a", Name: "payments", Enabled: true, CreatedAt: now, UpdatedAt: now},
		{ID: "route_2", ApplicationID: "app_a", Name: "backups", Enabled: true, CreatedAt: now, UpdatedAt: now},
		{ID: "route_3", ApplicationID: "app_b", Name: "payments", Enabled: true, CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.CreateRoute(ctx, route); err != nil {
			t.Fatalf("CreateRoute(%s): %v", route.ID, err)
		}
	}

	skippedAt := now.Add(time.Second)
	notification := &model.Notification{
		ID: "ntf_skipped", ApplicationID: "app_a", RouteID: "route_1",
		Title: "low priority", Content: "body", Severity: model.SeverityInfo,
		Metadata: json.RawMessage(`{}`), Status: model.StatusSkipped,
		IdempotencyKey: "shared", IdempotencyFingerprint: "fp-1",
		CreatedAt: now, FinishedAt: &skippedAt,
	}
	deliveries := []model.Delivery{
		{
			ID: "dlv_skip_1", NotificationID: "ntf_skipped", ChannelID: "ch_im",
			ChannelName: "im", ChannelType: model.ChannelTypeIMPushBridge,
			ChannelConfig: json.RawMessage(`{"url":"https://example.invalid/send","secret":"***"}`),
			Status:        model.DeliveryStatusSkipped, SkipReason: model.SkipReasonSeverityBelowMinimum,
			CreatedAt: now, FinishedAt: &skippedAt,
		},
		{
			ID: "dlv_skip_2", NotificationID: "ntf_skipped", ChannelID: "ch_off",
			ChannelName: "off", ChannelType: model.ChannelTypeLog,
			ChannelConfig: json.RawMessage(`{}`),
			Status:        model.DeliveryStatusSkipped, SkipReason: model.SkipReasonChannelDisabled,
			CreatedAt: now, FinishedAt: &skippedAt,
		},
	}
	if err := st.CreateNotification(ctx, notification, deliveries); err != nil {
		t.Fatalf("CreateNotification() error = %v", err)
	}

	got, err := st.GetNotification(ctx, notification.ID)
	if err != nil {
		t.Fatalf("GetNotification() error = %v", err)
	}
	if got.RouteID != "route_1" || got.RouteName != "payments" ||
		got.Status != model.StatusSkipped || got.FinishedAt == nil || !got.FinishedAt.Equal(skippedAt) {
		t.Fatalf("notification = %+v", got)
	}
	if len(got.Deliveries) != 2 {
		t.Fatalf("deliveries = %+v", got.Deliveries)
	}
	if got.Deliveries[0].ChannelName != "im" || got.Deliveries[0].Status != model.DeliveryStatusSkipped ||
		got.Deliveries[0].SkipReason != model.SkipReasonSeverityBelowMinimum ||
		got.Deliveries[0].FinishedAt == nil || !got.Deliveries[0].FinishedAt.Equal(skippedAt) ||
		string(got.Deliveries[0].ChannelConfig) != `{"url":"https://example.invalid/send","secret":"***"}` {
		t.Fatalf("first skipped delivery = %+v", got.Deliveries[0])
	}
	if got.Deliveries[1].SkipReason != model.SkipReasonChannelDisabled || len(got.Deliveries[1].Attempts) != 0 {
		t.Fatalf("second skipped delivery = %+v", got.Deliveries[1])
	}
	var attempts int
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM delivery_attempts WHERE delivery_id IN ('dlv_skip_1', 'dlv_skip_2')`).Scan(&attempts); err != nil {
		t.Fatalf("count skipped attempts: %v", err)
	}
	if attempts != 0 {
		t.Fatalf("skipped deployment attempts = %d, want 0", attempts)
	}

	// Renaming a route is reflected immediately in notification queries.
	if err := st.UpdateRoute(ctx, &model.SendRoute{
		ID: "route_1", ApplicationID: "app_a", Name: "payments-v2", Enabled: true,
		CreatedAt: now, UpdatedAt: now.Add(time.Minute),
	}, false); err != nil {
		t.Fatalf("UpdateRoute(rename): %v", err)
	}
	items, total, err := st.ListNotifications(ctx, model.NotificationFilter{
		RouteID: "route_1", Status: model.StatusSkipped,
		DeliveryStatus: model.DeliveryStatusSkipped, Channel: "im", Limit: 10,
	})
	if err != nil || total != 1 || len(items) != 1 || items[0].RouteName != "payments-v2" {
		t.Fatalf("ListNotifications(route/skipped) = %+v, total %d, err %v", items, total, err)
	}
	exported, err := st.ExportNotifications(ctx, model.NotificationFilter{RouteID: "route_1"})
	if err != nil || len(exported) != 1 || len(exported[0].Deliveries) != 2 ||
		exported[0].Deliveries[0].SkipReason == "" {
		t.Fatalf("ExportNotifications(route) = %+v, %v", exported, err)
	}

	insertScoped := func(id, appID, routeID, key string) error {
		return st.CreateNotification(ctx, &model.Notification{
			ID: id, ApplicationID: appID, RouteID: routeID,
			Title: id, Content: "body", Severity: model.SeverityInfo,
			Metadata: json.RawMessage(`{}`), Status: model.StatusSuccess,
			IdempotencyKey: key, CreatedAt: now,
		}, nil)
	}
	if err := insertScoped("ntf_r1", "app_a", "route_1", "shared"); err == nil {
		t.Fatal("duplicate idempotency key in same route scope succeeded")
	}
	if err := insertScoped("ntf_r2", "app_a", "route_2", "shared"); err != nil {
		t.Fatalf("same key different route in same application: %v", err)
	}
	if err := insertScoped("ntf_r3", "app_b", "route_3", "shared"); err != nil {
		t.Fatalf("same key different application route: %v", err)
	}
	if err := insertScoped("ntf_legacy_same_key", "app_a", "", "shared"); err != nil {
		t.Fatalf("legacy application scope same key: %v", err)
	}
	if err := insertScoped("ntf_admin_same_key", "", "", "shared"); err != nil {
		t.Fatalf("admin empty scope same key: %v", err)
	}
	for _, tc := range []struct {
		scope  model.IdempotencyScope
		wantID string
	}{
		{model.IdempotencyScope{RouteID: "route_1"}, "ntf_skipped"},
		{model.IdempotencyScope{RouteID: "route_2"}, "ntf_r2"},
		{model.IdempotencyScope{RouteID: "route_3"}, "ntf_r3"},
		{model.IdempotencyScope{ApplicationID: "app_a"}, "ntf_legacy_same_key"},
		{model.IdempotencyScope{}, "ntf_admin_same_key"},
	} {
		found, err := st.GetNotificationByIdempotencyKey(ctx, tc.scope, "shared")
		if err != nil {
			t.Fatalf("GetNotificationByIdempotencyKey(%+v) error = %v", tc.scope, err)
		}
		if found.ID != tc.wantID || found.RouteName == "" && tc.scope.RouteID != "" {
			t.Fatalf("GetNotificationByIdempotencyKey(%+v) = %+v, want %s", tc.scope, found, tc.wantID)
		}
	}
}

func TestRouteStoreFailoverModeAndDeliveryOrder(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	app := &model.Application{ID: "app_failover", Name: "Failover App", Enabled: true, CreatedAt: now, UpdatedAt: now}
	if err := st.CreateApplication(ctx, app); err != nil {
		t.Fatalf("CreateApplication(): %v", err)
	}
	for _, ch := range []*model.Channel{
		{ID: "ch_alpha", Name: "alpha", Type: model.ChannelTypeLog, Enabled: true, Config: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now},
		{ID: "ch_beta", Name: "beta", Type: model.ChannelTypeLog, Enabled: true, Config: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.CreateChannel(ctx, ch); err != nil {
			t.Fatalf("CreateChannel(%s): %v", ch.ID, err)
		}
	}

	route := &model.SendRoute{
		ID: "route_failover", ApplicationID: app.ID, Name: "primary-backup", Enabled: true,
		DeliveryMode: model.DeliveryModeFailover,
		Channels: []model.RouteChannel{
			{ChannelID: "ch_beta", MinSeverity: model.SeverityInfo, Position: 2},
			{ChannelID: "ch_alpha", MinSeverity: model.SeverityWarning, Position: 1},
		},
		CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateRoute(ctx, route); err != nil {
		t.Fatalf("CreateRoute(failover): %v", err)
	}
	got, err := st.GetRoute(ctx, route.ID)
	if err != nil {
		t.Fatalf("GetRoute(failover): %v", err)
	}
	if got.DeliveryMode != model.DeliveryModeFailover {
		t.Fatalf("delivery_mode = %q, want failover", got.DeliveryMode)
	}
	if len(got.Channels) != 2 || got.Channels[0].ChannelID != "ch_alpha" || got.Channels[0].Position != 1 ||
		got.Channels[1].ChannelID != "ch_beta" || got.Channels[1].Position != 2 {
		t.Fatalf("failover channels order = %+v, want alpha(pos1), beta(pos2)", got.Channels)
	}

	// Broadcast routes retain the historical name-sorted response order.
	broadcast := &model.SendRoute{
		ID: "route_broadcast", ApplicationID: app.ID, Name: "broadcast", Enabled: true,
		Channels: []model.RouteChannel{
			{ChannelID: "ch_beta", MinSeverity: model.SeverityInfo, Position: 1},
			{ChannelID: "ch_alpha", MinSeverity: model.SeverityInfo, Position: 2},
		},
		CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateRoute(ctx, broadcast); err != nil {
		t.Fatalf("CreateRoute(broadcast): %v", err)
	}
	gotBroadcast, err := st.GetRoute(ctx, broadcast.ID)
	if err != nil {
		t.Fatalf("GetRoute(broadcast): %v", err)
	}
	if gotBroadcast.DeliveryMode != model.DeliveryModeBroadcast ||
		len(gotBroadcast.Channels) != 2 || gotBroadcast.Channels[0].ChannelID != "ch_alpha" {
		t.Fatalf("broadcast route = %+v", gotBroadcast)
	}

	all, err := st.ListRoutes(ctx, app.ID)
	if err != nil {
		t.Fatalf("ListRoutes(): %v", err)
	}
	byID := make(map[string]*model.SendRoute)
	for i := range all {
		byID[all[i].ID] = &all[i]
	}
	if byID[route.ID] == nil || byID[route.ID].Channels[0].ChannelID != "ch_alpha" {
		t.Fatalf("ListRoutes(failover) = %+v", byID[route.ID])
	}

	// Replacing failover bindings must persist the submitted positions.
	got.Channels = []model.RouteChannel{
		{ChannelID: "ch_beta", MinSeverity: model.SeverityInfo, Position: 1},
		{ChannelID: "ch_alpha", MinSeverity: model.SeverityWarning, Position: 2},
	}
	got.UpdatedAt = now.Add(time.Minute)
	if err := st.UpdateRoute(ctx, got, true); err != nil {
		t.Fatalf("UpdateRoute(replace failover order): %v", err)
	}
	reordered, err := st.GetRoute(ctx, route.ID)
	if err != nil {
		t.Fatalf("GetRoute(after reorder): %v", err)
	}
	if len(reordered.Channels) != 2 || reordered.Channels[0].ChannelID != "ch_beta" ||
		reordered.Channels[0].Position != 1 || reordered.Channels[1].ChannelID != "ch_alpha" ||
		reordered.Channels[1].Position != 2 {
		t.Fatalf("reordered failover channels = %+v, want beta(pos1), alpha(pos2)", reordered.Channels)
	}

	finishedAt := now.Add(time.Second)
	notification := &model.Notification{
		ID: "ntf_failover", ApplicationID: app.ID, RouteID: route.ID,
		Title: "failover", Content: "body", Severity: model.SeverityInfo,
		Metadata: json.RawMessage(`{}`), Status: model.StatusSuccess,
		DeliveryMode: model.DeliveryModeFailover, CreatedAt: now, FinishedAt: &finishedAt,
	}
	deliveries := []model.Delivery{
		{ID: "dlv_fail_beta", NotificationID: notification.ID, ChannelID: "ch_beta", ChannelName: "beta",
			ChannelType: model.ChannelTypeLog, ChannelConfig: json.RawMessage(`{}`),
			Status: model.DeliveryStatusSuccess, Position: 2, CreatedAt: now, FinishedAt: &finishedAt},
		{ID: "dlv_fail_alpha", NotificationID: notification.ID, ChannelID: "ch_alpha", ChannelName: "alpha",
			ChannelType: model.ChannelTypeLog, ChannelConfig: json.RawMessage(`{}`),
			Status: model.DeliveryStatusPending, Position: 1, CreatedAt: now},
	}
	if err := st.CreateNotification(ctx, notification, deliveries); err != nil {
		t.Fatalf("CreateNotification(failover): %v", err)
	}
	gotNotification, err := st.GetNotification(ctx, notification.ID)
	if err != nil {
		t.Fatalf("GetNotification(failover): %v", err)
	}
	if gotNotification.DeliveryMode != model.DeliveryModeFailover {
		t.Fatalf("notification delivery_mode = %q, want failover", gotNotification.DeliveryMode)
	}
	if len(gotNotification.Deliveries) != 2 || gotNotification.Deliveries[0].ChannelID != "ch_alpha" ||
		gotNotification.Deliveries[0].Position != 1 || gotNotification.Deliveries[1].ChannelID != "ch_beta" ||
		gotNotification.Deliveries[1].Position != 2 {
		t.Fatalf("notification delivery order = %+v", gotNotification.Deliveries)
	}
	if err := st.MarkDeliverySkipped(ctx, "dlv_fail_alpha", model.SkipReasonPreviousChannelSucceeded, finishedAt); err != nil {
		t.Fatalf("MarkDeliverySkipped(): %v", err)
	}
	afterSkip, err := st.GetNotification(ctx, notification.ID)
	if err != nil {
		t.Fatalf("GetNotification(after skip): %v", err)
	}
	skipped := afterSkip.Deliveries[0]
	if skipped.Status != model.DeliveryStatusSkipped || skipped.SkipReason != model.SkipReasonPreviousChannelSucceeded ||
		skipped.FinishedAt == nil || !skipped.FinishedAt.Equal(finishedAt) || len(skipped.Attempts) != 0 {
		t.Fatalf("skipped delivery = %+v", skipped)
	}
}

func TestRecoverInterruptedFailoverWithSuccessSkipsRemaining(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	notification := &model.Notification{
		ID: "ntf_failover_interrupted", Title: "interrupted failover", Content: "body",
		Severity: model.SeverityInfo, Metadata: json.RawMessage(`{}`), Status: model.StatusProcessing,
		DeliveryMode: model.DeliveryModeFailover, CreatedAt: now,
	}
	deliveries := []model.Delivery{
		{ID: "dlv_fail_1", NotificationID: notification.ID, ChannelID: "ch_a", ChannelName: "a",
			ChannelType: model.ChannelTypeLog, ChannelConfig: json.RawMessage(`{}`),
			Status: model.DeliveryStatusSuccess, Position: 1, CreatedAt: now},
		{ID: "dlv_fail_2", NotificationID: notification.ID, ChannelID: "ch_b", ChannelName: "b",
			ChannelType: model.ChannelTypeLog, ChannelConfig: json.RawMessage(`{}`),
			Status: model.DeliveryStatusPending, Position: 2, CreatedAt: now},
		{ID: "dlv_fail_3", NotificationID: notification.ID, ChannelID: "ch_c", ChannelName: "c",
			ChannelType: model.ChannelTypeLog, ChannelConfig: json.RawMessage(`{}`),
			Status: model.DeliveryStatusPending, Position: 3, CreatedAt: now},
	}
	if err := st.CreateNotification(ctx, notification, deliveries); err != nil {
		t.Fatalf("CreateNotification(): %v", err)
	}
	recoveredAt := now.Add(2 * time.Second)
	count, err := st.RecoverInterrupted(ctx, recoveredAt)
	if err != nil || count != 1 {
		t.Fatalf("RecoverInterrupted() = %d, %v, want 1", count, err)
	}
	got, err := st.GetNotification(ctx, notification.ID)
	if err != nil {
		t.Fatalf("GetNotification(): %v", err)
	}
	if got.Status != model.StatusSuccess || got.FinishedAt == nil || !got.FinishedAt.Equal(recoveredAt) {
		t.Fatalf("recovered failover notification = %+v", got)
	}
	if got.Deliveries[0].Status != model.DeliveryStatusSuccess {
		t.Fatalf("first delivery = %+v", got.Deliveries[0])
	}
	for _, d := range got.Deliveries[1:] {
		if d.Status != model.DeliveryStatusSkipped || d.SkipReason != model.SkipReasonPreviousChannelSucceeded ||
			len(d.Attempts) != 0 || d.Error != "" || d.FinishedAt == nil || !d.FinishedAt.Equal(recoveredAt) {
			t.Fatalf("post-success recovered delivery = %+v", d)
		}
	}
}
