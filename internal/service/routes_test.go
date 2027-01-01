package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"notify-hub/internal/channel"
	"notify-hub/internal/model"
	"notify-hub/internal/service"
	"notify-hub/internal/store"
)

func TestRouteServiceLifecycle(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	ctx := t.Context()

	appA, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "支付系统"})
	if err != nil {
		t.Fatalf("CreateApplication(A): %v", err)
	}
	appB, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "备份系统"})
	if err != nil {
		t.Fatalf("CreateApplication(B): %v", err)
	}
	logChannel := createTestChannel(t, svc, "log", json.RawMessage(`{"level":"info"}`))
	disabled := false
	imChannel, err := svc.CreateChannel(ctx, service.ChannelInput{
		Name: "im", Type: model.ChannelTypeIMPushBridge, Enabled: &disabled,
		Config: json.RawMessage(`{"url":"https://127.0.0.1/send","secret":"route-secret-value"}`),
	})
	if err != nil {
		t.Fatalf("CreateChannel(im): %v", err)
	}

	created, err := svc.CreateRoute(ctx, service.RouteInput{
		ApplicationID: appA.ID,
		Name:          "  payment-alerts  ",
		Channels: []service.RouteChannelInput{
			{ChannelID: logChannel.ID},
			{ChannelID: imChannel.ID, MinSeverity: model.SeverityWarning},
		},
	})
	if err != nil {
		t.Fatalf("CreateRoute(): %v", err)
	}
	if created.ID == "" || created.ApplicationID != appA.ID || created.ApplicationName != "支付系统" ||
		created.Name != "payment-alerts" || !created.Enabled ||
		created.CreatedAt.IsZero() || created.UpdatedAt.IsZero() {
		t.Fatalf("created route = %+v", created)
	}
	if len(created.Channels) != 2 {
		t.Fatalf("created route channels = %+v", created.Channels)
	}
	// Route channels are ordered by channel name: im before log.
	if created.Channels[0].ChannelID != imChannel.ID || created.Channels[0].ChannelName != "im" ||
		created.Channels[0].ChannelType != model.ChannelTypeIMPushBridge ||
		created.Channels[0].ChannelEnabled || created.Channels[0].MinSeverity != model.SeverityWarning {
		t.Fatalf("disabled binding = %+v", created.Channels[0])
	}
	if created.Channels[1].ChannelID != logChannel.ID || !created.Channels[1].ChannelEnabled ||
		created.Channels[1].MinSeverity != model.SeverityInfo {
		t.Fatalf("default binding = %+v", created.Channels[1])
	}
	encoded, err := json.Marshal(created)
	if err != nil {
		t.Fatalf("marshal route: %v", err)
	}
	if strings.Contains(string(encoded), "route-secret-value") || strings.Contains(string(encoded), `"config"`) {
		t.Fatalf("route response leaked channel config: %s", encoded)
	}

	otherAppRoute, err := svc.CreateRoute(ctx, service.RouteInput{
		ApplicationID: appB.ID,
		Name:          "payment-alerts",
		Enabled:       &disabled,
		Channels:      []service.RouteChannelInput{{ChannelID: logChannel.ID, MinSeverity: model.SeverityCritical}},
	})
	if err != nil {
		t.Fatalf("CreateRoute(same name other application): %v", err)
	}
	if otherAppRoute.Enabled || otherAppRoute.Channels[0].MinSeverity != model.SeverityCritical {
		t.Fatalf("other application route = %+v", otherAppRoute)
	}

	if _, err := svc.CreateRoute(ctx, service.RouteInput{
		ApplicationID: appA.ID, Name: "payment-alerts",
		Channels: []service.RouteChannelInput{{ChannelID: logChannel.ID}},
	}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("CreateRoute(duplicate name) error = %v, want store.ErrConflict", err)
	}

	invalidInputs := []struct {
		name string
		in   service.RouteInput
		want error
	}{
		{"missing application", service.RouteInput{Name: "x", Channels: []service.RouteChannelInput{{ChannelID: logChannel.ID}}}, service.ErrInvalidInput},
		{"unknown application", service.RouteInput{ApplicationID: "missing", Name: "x", Channels: []service.RouteChannelInput{{ChannelID: logChannel.ID}}}, service.ErrInvalidInput},
		{"blank name", service.RouteInput{ApplicationID: appA.ID, Name: "   ", Channels: []service.RouteChannelInput{{ChannelID: logChannel.ID}}}, service.ErrInvalidInput},
		{"long name", service.RouteInput{ApplicationID: appA.ID, Name: strings.Repeat("路", 101), Channels: []service.RouteChannelInput{{ChannelID: logChannel.ID}}}, service.ErrInvalidInput},
		{"no channels", service.RouteInput{ApplicationID: appA.ID, Name: "x"}, service.ErrInvalidInput},
		{"blank channel", service.RouteInput{ApplicationID: appA.ID, Name: "x", Channels: []service.RouteChannelInput{{}}}, service.ErrInvalidInput},
		{"duplicate channel", service.RouteInput{ApplicationID: appA.ID, Name: "x", Channels: []service.RouteChannelInput{{ChannelID: logChannel.ID}, {ChannelID: " " + logChannel.ID}}}, service.ErrInvalidInput},
		{"unknown channel", service.RouteInput{ApplicationID: appA.ID, Name: "x", Channels: []service.RouteChannelInput{{ChannelID: "missing"}}}, service.ErrChannelNotFound},
		{"invalid min severity", service.RouteInput{ApplicationID: appA.ID, Name: "x", Channels: []service.RouteChannelInput{{ChannelID: logChannel.ID, MinSeverity: "loud"}}}, service.ErrInvalidInput},
	}
	tooMany := make([]service.RouteChannelInput, 101)
	for i := range tooMany {
		tooMany[i] = service.RouteChannelInput{ChannelID: "channel-" + string(rune('a'+i%26)) + strings.Repeat("x", i/26+1)}
	}
	invalidInputs = append(invalidInputs, struct {
		name string
		in   service.RouteInput
		want error
	}{"too many channels", service.RouteInput{ApplicationID: appA.ID, Name: "x", Channels: tooMany}, service.ErrInvalidInput})
	for _, tc := range invalidInputs {
		if _, err := svc.CreateRoute(ctx, tc.in); !errors.Is(err, tc.want) {
			t.Fatalf("CreateRoute(%s) error = %v, want %v", tc.name, err, tc.want)
		}
	}

	got, err := svc.GetRoute(ctx, created.ID)
	if err != nil || got.ID != created.ID || got.Name != "payment-alerts" {
		t.Fatalf("GetRoute() = %+v, %v", got, err)
	}
	if _, err := svc.GetRoute(ctx, "missing"); !errors.Is(err, service.ErrRouteNotFound) {
		t.Fatalf("GetRoute(missing) error = %v, want ErrRouteNotFound", err)
	}

	all, err := svc.ListRoutes(ctx, "")
	if err != nil || len(all) != 2 {
		t.Fatalf("ListRoutes(all) = %+v, %v", all, err)
	}
	onlyA, err := svc.ListRoutes(ctx, " "+appA.ID+" ")
	if err != nil || len(onlyA) != 1 || onlyA[0].ID != created.ID {
		t.Fatalf("ListRoutes(appA) = %+v, %v", onlyA, err)
	}

	newName := "  ready-alerts  "
	enabled := true
	replacement := []service.RouteChannelInput{{ChannelID: logChannel.ID, MinSeverity: model.SeverityCritical}}
	updated, err := svc.UpdateRoute(ctx, created.ID, service.RoutePatch{
		Name: &newName, Enabled: &enabled, Channels: &replacement,
	})
	if err != nil {
		t.Fatalf("UpdateRoute(): %v", err)
	}
	if updated.Name != "ready-alerts" || !updated.Enabled || len(updated.Channels) != 1 ||
		updated.Channels[0].ChannelID != logChannel.ID || updated.Channels[0].MinSeverity != model.SeverityCritical {
		t.Fatalf("updated route = %+v", updated)
	}
	reloaded, err := svc.GetRoute(ctx, created.ID)
	if err != nil || reloaded.Name != "ready-alerts" || len(reloaded.Channels) != 1 ||
		reloaded.Channels[0].MinSeverity != model.SeverityCritical {
		t.Fatalf("reloaded route = %+v, %v", reloaded, err)
	}

	if _, err := svc.UpdateRoute(ctx, created.ID, service.RoutePatch{}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("UpdateRoute(empty) error = %v, want ErrInvalidInput", err)
	}
	if _, err := svc.UpdateRoute(ctx, "missing", service.RoutePatch{Enabled: &enabled}); !errors.Is(err, service.ErrRouteNotFound) {
		t.Fatalf("UpdateRoute(missing) error = %v, want ErrRouteNotFound", err)
	}
	duplicateName := otherAppRoute.Name
	if _, err := svc.UpdateRoute(ctx, "missing", service.RoutePatch{Name: &duplicateName}); !errors.Is(err, service.ErrRouteNotFound) {
		t.Fatalf("UpdateRoute(missing rename) error = %v, want ErrRouteNotFound", err)
	}
	duplicateOnA, err := svc.CreateRoute(ctx, service.RouteInput{
		ApplicationID: appA.ID, Name: "second", Channels: []service.RouteChannelInput{{ChannelID: logChannel.ID}},
	})
	if err != nil {
		t.Fatalf("CreateRoute(second on A): %v", err)
	}
	if _, err := svc.UpdateRoute(ctx, duplicateOnA.ID, service.RoutePatch{Name: &newName}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("UpdateRoute(duplicate name) error = %v, want store.ErrConflict", err)
	}
	missingMin := []service.RouteChannelInput{{ChannelID: logChannel.ID}}
	if _, err := svc.UpdateRoute(ctx, created.ID, service.RoutePatch{Channels: &missingMin}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("UpdateRoute(missing min_severity) error = %v, want ErrInvalidInput", err)
	}
	emptyChannels := []service.RouteChannelInput{}
	if _, err := svc.UpdateRoute(ctx, created.ID, service.RoutePatch{Channels: &emptyChannels}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("UpdateRoute(empty channels) error = %v, want ErrInvalidInput", err)
	}
	invalidChannel := []service.RouteChannelInput{{ChannelID: "missing", MinSeverity: model.SeverityInfo}}
	if _, err := svc.UpdateRoute(ctx, created.ID, service.RoutePatch{Channels: &invalidChannel}); !errors.Is(err, service.ErrChannelNotFound) {
		t.Fatalf("UpdateRoute(unknown channel) error = %v, want ErrChannelNotFound", err)
	}
	invalidSeverity := []service.RouteChannelInput{{ChannelID: logChannel.ID, MinSeverity: "loud"}}
	if _, err := svc.UpdateRoute(ctx, created.ID, service.RoutePatch{Channels: &invalidSeverity}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("UpdateRoute(invalid min_severity) error = %v, want ErrInvalidInput", err)
	}
	// Failed updates leave the route unchanged.
	still, err := svc.GetRoute(ctx, created.ID)
	if err != nil || still.Name != "ready-alerts" || len(still.Channels) != 1 ||
		still.Channels[0].MinSeverity != model.SeverityCritical {
		t.Fatalf("route changed after failed updates: %+v, %v", still, err)
	}
}

func TestRouteServiceDeliveryModeAndChannelOrder(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	ctx := t.Context()
	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "路由模式应用"})
	if err != nil {
		t.Fatalf("CreateApplication(): %v", err)
	}
	first := createLogChannel(t, svc, "z-primary", true)
	second := createLogChannel(t, svc, "a-backup", true)

	created, err := svc.CreateRoute(ctx, service.RouteInput{
		ApplicationID: app.ID,
		Name:          "failover-route",
		DeliveryMode:  model.DeliveryModeFailover,
		Channels: []service.RouteChannelInput{
			{ChannelID: first.ID, MinSeverity: model.SeverityWarning},
			{ChannelID: second.ID, MinSeverity: model.SeverityInfo},
		},
	})
	if err != nil {
		t.Fatalf("CreateRoute(failover): %v", err)
	}
	if created.DeliveryMode != model.DeliveryModeFailover {
		t.Fatalf("delivery_mode = %q, want failover", created.DeliveryMode)
	}
	if len(created.Channels) != 2 || created.Channels[0].ChannelID != first.ID || created.Channels[0].Position != 1 ||
		created.Channels[1].ChannelID != second.ID || created.Channels[1].Position != 2 {
		t.Fatalf("failover channels order = %+v, want first then second", created.Channels)
	}

	defaultRoute, err := svc.CreateRoute(ctx, service.RouteInput{
		ApplicationID: app.ID,
		Name:          "broadcast-route",
		Channels: []service.RouteChannelInput{
			{ChannelID: first.ID, MinSeverity: model.SeverityInfo},
			{ChannelID: second.ID, MinSeverity: model.SeverityInfo},
		},
	})
	if err != nil {
		t.Fatalf("CreateRoute(default): %v", err)
	}
	if defaultRoute.DeliveryMode != model.DeliveryModeBroadcast {
		t.Fatalf("default delivery_mode = %q, want broadcast", defaultRoute.DeliveryMode)
	}
	if defaultRoute.Channels[0].ChannelID != second.ID || defaultRoute.Channels[1].ChannelID != first.ID {
		t.Fatalf("broadcast channels = %+v, want name order a-backup then z-primary", defaultRoute.Channels)
	}

	broadcastMode := model.DeliveryModeBroadcast
	updated, err := svc.UpdateRoute(ctx, created.ID, service.RoutePatch{DeliveryMode: &broadcastMode})
	if err != nil {
		t.Fatalf("UpdateRoute(delivery_mode only): %v", err)
	}
	if updated.DeliveryMode != model.DeliveryModeBroadcast || len(updated.Channels) != 2 ||
		updated.Channels[0].ChannelID != second.ID {
		t.Fatalf("updated route = %+v", updated)
	}
	failoverMode := model.DeliveryModeFailover
	updated, err = svc.UpdateRoute(ctx, created.ID, service.RoutePatch{DeliveryMode: &failoverMode})
	if err != nil {
		t.Fatalf("UpdateRoute(back to failover): %v", err)
	}
	if updated.DeliveryMode != model.DeliveryModeFailover ||
		updated.Channels[0].ChannelID != first.ID || updated.Channels[1].ChannelID != second.ID {
		t.Fatalf("failover order after mode toggle = %+v", updated.Channels)
	}

	invalid := model.DeliveryMode("round-robin")
	if _, err := svc.CreateRoute(ctx, service.RouteInput{
		ApplicationID: app.ID, Name: "invalid-mode", DeliveryMode: invalid,
		Channels: []service.RouteChannelInput{{ChannelID: first.ID, MinSeverity: model.SeverityInfo}},
	}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("CreateRoute(invalid delivery_mode) error = %v, want ErrInvalidInput", err)
	}
	if _, err := svc.UpdateRoute(ctx, created.ID, service.RoutePatch{DeliveryMode: &invalid}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("UpdateRoute(invalid delivery_mode) error = %v, want ErrInvalidInput", err)
	}
}

type blockingRouteGetStore struct {
	store.Store
	targetID string
	gate     chan struct{}
	release  chan struct{}
	mu       sync.Mutex
	armed    bool
}

func (s *blockingRouteGetStore) arm() {
	s.mu.Lock()
	s.armed = true
	s.mu.Unlock()
}

func (s *blockingRouteGetStore) GetRoute(ctx context.Context, id string) (*model.SendRoute, error) {
	route, err := s.Store.GetRoute(ctx, id)
	if err == nil && id == s.targetID {
		s.mu.Lock()
		armed := s.armed
		if armed {
			s.armed = false
		}
		s.mu.Unlock()
		if armed {
			close(s.gate)
			<-s.release
		}
	}
	return route, err
}

func TestRouteUpdateChannelsAndModeConcurrentPreserveBoth(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "route-concurrent.db"), []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	registry, err := channel.NewRegistryWithPolicy(logger, []string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("build registry: %v", err)
	}
	base := service.New(st, registry, logger, 2*time.Second, 0)
	app, err := base.CreateApplication(ctx, service.ApplicationInput{Name: "并发路由"})
	if err != nil {
		t.Fatalf("CreateApplication(): %v", err)
	}
	first := createLogChannel(t, base, "z-primary", true)
	second := createLogChannel(t, base, "a-backup", true)
	route, err := base.CreateRoute(ctx, service.RouteInput{
		ApplicationID: app.ID,
		Name:          "concurrent-update",
		Channels: []service.RouteChannelInput{
			{ChannelID: first.ID, MinSeverity: model.SeverityInfo},
			{ChannelID: second.ID, MinSeverity: model.SeverityInfo},
		},
	})
	if err != nil {
		t.Fatalf("CreateRoute(): %v", err)
	}

	wrapped := &blockingRouteGetStore{
		Store: st, targetID: route.ID, gate: make(chan struct{}), release: make(chan struct{}),
	}
	svc := service.New(wrapped, registry, logger, 2*time.Second, 0)
	newChannels := []service.RouteChannelInput{
		{ChannelID: second.ID, MinSeverity: model.SeverityInfo},
		{ChannelID: first.ID, MinSeverity: model.SeverityWarning},
	}
	wrapped.arm()
	channelsDone := make(chan error, 1)
	go func() {
		_, err := svc.UpdateRoute(ctx, route.ID, service.RoutePatch{Channels: &newChannels})
		channelsDone <- err
	}()
	select {
	case <-wrapped.gate:
	case <-time.After(2 * time.Second):
		t.Fatal("channels PATCH did not reach GetRoute")
	}

	failover := model.DeliveryModeFailover
	modeUpdated, err := svc.UpdateRoute(ctx, route.ID, service.RoutePatch{DeliveryMode: &failover})
	if err != nil {
		close(wrapped.release)
		t.Fatalf("mode PATCH during blocked channels PATCH: %v", err)
	}
	if modeUpdated.DeliveryMode != model.DeliveryModeFailover {
		close(wrapped.release)
		t.Fatalf("mode PATCH delivery_mode = %q, want failover", modeUpdated.DeliveryMode)
	}
	close(wrapped.release)
	select {
	case err := <-channelsDone:
		if err != nil {
			t.Fatalf("channels PATCH error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("channels PATCH did not finish")
	}

	final, err := svc.GetRoute(ctx, route.ID)
	if err != nil {
		t.Fatalf("GetRoute(final): %v", err)
	}
	if final.DeliveryMode != model.DeliveryModeFailover {
		t.Fatalf("final delivery_mode = %q, want failover (concurrent channels PATCH must not overwrite mode)", final.DeliveryMode)
	}
	if len(final.Channels) != 2 || final.Channels[0].ChannelID != second.ID ||
		final.Channels[0].MinSeverity != model.SeverityInfo || final.Channels[1].ChannelID != first.ID ||
		final.Channels[1].MinSeverity != model.SeverityWarning || final.Channels[0].Position != 1 ||
		final.Channels[1].Position != 2 {
		t.Fatalf("final channels = %+v, want second(pos1,info), first(pos2,warning)", final.Channels)
	}
}

func TestRouteUpdateChannelsReplacementPreservesFailoverOrder(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	ctx := t.Context()
	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "顺序更新"})
	if err != nil {
		t.Fatalf("CreateApplication(): %v", err)
	}
	first := createLogChannel(t, svc, "m-first", true)
	second := createLogChannel(t, svc, "n-second", true)
	route, err := svc.CreateRoute(ctx, service.RouteInput{
		ApplicationID: app.ID, Name: "reorder", DeliveryMode: model.DeliveryModeFailover,
		Channels: []service.RouteChannelInput{
			{ChannelID: first.ID, MinSeverity: model.SeverityInfo},
			{ChannelID: second.ID, MinSeverity: model.SeverityInfo},
		},
	})
	if err != nil {
		t.Fatalf("CreateRoute(): %v", err)
	}
	replacement := []service.RouteChannelInput{
		{ChannelID: second.ID, MinSeverity: model.SeverityWarning},
		{ChannelID: first.ID, MinSeverity: model.SeverityInfo},
	}
	updated, err := svc.UpdateRoute(ctx, route.ID, service.RoutePatch{Channels: &replacement})
	if err != nil {
		t.Fatalf("UpdateRoute(reorder): %v", err)
	}
	if len(updated.Channels) != 2 || updated.Channels[0].ChannelID != second.ID ||
		updated.Channels[0].MinSeverity != model.SeverityWarning || updated.Channels[1].ChannelID != first.ID {
		t.Fatalf("updated failover order = %+v, want second then first", updated.Channels)
	}
}
