package service_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"notify-hub/internal/qqbot"
	"notify-hub/internal/service"
	"notify-hub/internal/store"
)

type serviceBindBridge struct {
	mu         sync.Mutex
	nextID     int
	status     string
	appID      string
	secret     string
	gets       int
	deletes    []string
	failCreate bool
}

func (b *serviceBindBridge) handler(w http.ResponseWriter, r *http.Request) {
	const prefix = "/internal/qqbot/bind-sessions"
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodPost && r.URL.Path == prefix:
		b.mu.Lock()
		if b.failCreate {
			b.mu.Unlock()
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"code":"bridge_busy","message":"too many sessions"}}`))
			return
		}
		b.nextID++
		id := fmt.Sprintf("service-sess-%d", b.nextID)
		expires := time.Now().UTC().Add(5 * time.Minute).Format(time.RFC3339Nano)
		b.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": id, "qr_url": "https://q.qq.com/connect?task=" + id, "expires_at": expires,
		})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, prefix+"/"):
		b.mu.Lock()
		b.gets++
		status, appID, secret := b.status, b.appID, b.secret
		b.mu.Unlock()
		if status == "expired" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"bind_session_expired","message":"expired"}}`))
			return
		}
		payload := map[string]any{"status": status}
		if status == "pending" {
			payload["qr_url"] = "https://q.qq.com/connect?task=pending"
			payload["expires_at"] = time.Now().UTC().Add(5 * time.Minute).Format(time.RFC3339Nano)
		}
		if status == "succeeded" {
			payload["app_id"] = appID
			payload["client_secret"] = secret
		}
		_ = json.NewEncoder(w).Encode(payload)
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, prefix+"/"):
		b.mu.Lock()
		b.deletes = append(b.deletes, strings.TrimPrefix(r.URL.Path, prefix+"/"))
		b.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

func newQQBotBindService(t *testing.T) (*service.Service, *store.SQLiteStore, *serviceBindBridge) {
	t.Helper()
	svc, st := newTestService(t, 2*time.Second)
	bridge := &serviceBindBridge{status: "pending", appID: "1000000001", secret: "service-bind-secret"}
	server := httptest.NewServer(http.HandlerFunc(bridge.handler))
	t.Cleanup(server.Close)
	client, err := qqbot.NewClient(server.URL)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	manager := qqbot.NewBindSessionManager(client, 5*time.Minute)
	svc.SetQQBotBindSessionManager(manager)
	return svc, st, bridge
}

func startSucceededBindSession(t *testing.T, svc *service.Service, bridge *serviceBindBridge, appID, secret string) string {
	t.Helper()
	ctx := t.Context()
	bridge.mu.Lock()
	bridge.status = "succeeded"
	bridge.appID = appID
	bridge.secret = secret
	bridge.mu.Unlock()
	created, err := svc.CreateQQBotBindSession(ctx, "session:test")
	if err != nil {
		t.Fatalf("CreateQQBotBindSession() error = %v", err)
	}
	poll, err := svc.PollQQBotBindSession(ctx, "session:test", created.ID)
	if err != nil {
		t.Fatalf("PollQQBotBindSession() error = %v", err)
	}
	if poll.Status != "succeeded" || poll.AppID != appID {
		t.Fatalf("PollQQBotBindSession() = %+v", poll)
	}
	return created.ID
}

func TestQQBotBindAccountMutationsActivateBoundAccount(t *testing.T) {
	svc, _, bridge := newQQBotBindService(t)
	notifier := &recordingQQBotSyncNotifier{}
	svc.SetQQBotSyncNotifier(notifier)
	ctx := t.Context()

	bindID := startSucceededBindSession(t, svc, bridge, "1000000001", "scanned-secret-1")
	created, err := svc.CreateQQBotAccount(ctx, service.QQBotAccountInput{
		Name: "scanned-account", BindSessionID: bindID, Principal: "session:test",
	})
	if err != nil {
		t.Fatalf("CreateQQBotAccount(bind) error = %v", err)
	}
	if len(notifier.activated) != 1 || notifier.activated[0] != created.ID {
		t.Fatalf("activated after bind create = %v, want [%s]", notifier.activated, created.ID)
	}

	// Manual account creation does not activate a temporary connection.
	if _, err := svc.CreateQQBotAccount(ctx, service.QQBotAccountInput{
		Name: "manual-account", AppID: "1000000002", ClientSecret: "manual-secret",
	}); err != nil {
		t.Fatalf("CreateQQBotAccount(manual) error = %v", err)
	}
	if len(notifier.activated) != 1 {
		t.Fatalf("activated after manual create = %v, want only bind account", notifier.activated)
	}

	updateBindID := startSucceededBindSession(t, svc, bridge, "1000000001", "scanned-secret-2")
	if _, err := svc.UpdateQQBotAccount(ctx, created.ID, service.QQBotAccountPatch{
		BindSessionID: &updateBindID, Principal: "session:test",
	}); err != nil {
		t.Fatalf("UpdateQQBotAccount(bind) error = %v", err)
	}
	if len(notifier.activated) != 2 || notifier.activated[1] != created.ID {
		t.Fatalf("activated after bind update = %v, want [%s %s]", notifier.activated, created.ID, created.ID)
	}
}

func TestQQBotAccountCreateAndUpdateFromBindSession(t *testing.T) {
	svc, st, bridge := newQQBotBindService(t)
	ctx := t.Context()

	bindID := startSucceededBindSession(t, svc, bridge, "1000000001", "scanned-secret-1")
	created, err := svc.CreateQQBotAccount(ctx, service.QQBotAccountInput{
		Name: "scanned-account", BindSessionID: bindID, Principal: "session:test",
	})
	if err != nil {
		t.Fatalf("CreateQQBotAccount(bind) error = %v", err)
	}
	if created.AppID != "1000000001" || created.ClientSecret != "scanned-secret-1" {
		t.Fatalf("created account = %+v", created)
	}
	stored, err := st.GetQQBotAccount(ctx, created.ID)
	if err != nil || stored.ClientSecret != "scanned-secret-1" {
		t.Fatalf("stored account = %+v, %v", stored, err)
	}
	if _, err := svc.CreateQQBotAccount(ctx, service.QQBotAccountInput{
		Name: "reuse", BindSessionID: bindID, Principal: "session:test",
	}); !errors.Is(err, service.ErrQQBotBindSessionExpired) {
		t.Fatalf("reused bind session error = %v, want ErrQQBotBindSessionExpired", err)
	}
	bridge.mu.Lock()
	if len(bridge.deletes) != 1 {
		t.Fatalf("bridge deletes = %v, want one delete for consumed session", bridge.deletes)
	}
	bridge.mu.Unlock()

	// Update an existing account with a same-AppID scan.
	updateBindID := startSucceededBindSession(t, svc, bridge, "1000000001", "scanned-secret-2")
	updated, err := svc.UpdateQQBotAccount(ctx, created.ID, service.QQBotAccountPatch{
		BindSessionID: &updateBindID, Principal: "session:test",
	})
	if err != nil {
		t.Fatalf("UpdateQQBotAccount(bind) error = %v", err)
	}
	if updated.AppID != "1000000001" || updated.ClientSecret != "scanned-secret-2" {
		t.Fatalf("updated account = %+v", updated)
	}
	stored, _ = st.GetQQBotAccount(ctx, created.ID)
	if stored.ClientSecret != "scanned-secret-2" {
		t.Fatalf("stored rotated secret = %q", stored.ClientSecret)
	}

	// Updating with a different scanned AppID is rejected and consumes the session.
	mismatchBindID := startSucceededBindSession(t, svc, bridge, "1000000002", "other-secret")
	if _, err := svc.UpdateQQBotAccount(ctx, created.ID, service.QQBotAccountPatch{
		BindSessionID: &mismatchBindID, Principal: "session:test",
	}); !errors.Is(err, service.ErrQQBotAccountAppIDMismatch) {
		t.Fatalf("UpdateQQBotAccount(mismatch) error = %v, want ErrQQBotAccountAppIDMismatch", err)
	}
	if _, err := svc.UpdateQQBotAccount(ctx, created.ID, service.QQBotAccountPatch{
		BindSessionID: &mismatchBindID, Principal: "session:test",
	}); !errors.Is(err, service.ErrQQBotBindSessionExpired) {
		t.Fatalf("mismatch session reuse error = %v, want ErrQQBotBindSessionExpired", err)
	}
}

func TestQQBotAccountBindSessionValidationAndSaveFailureConsumesSession(t *testing.T) {
	svc, _, bridge := newQQBotBindService(t)
	ctx := t.Context()

	// Pending session cannot be consumed; canceling/unknown sessions are expired.
	bridge.mu.Lock()
	bridge.status = "pending"
	bridge.mu.Unlock()
	created, err := svc.CreateQQBotBindSession(ctx, "session:test")
	if err != nil {
		t.Fatalf("CreateQQBotBindSession() error = %v", err)
	}
	if _, err := svc.CreateQQBotAccount(ctx, service.QQBotAccountInput{
		Name: "pending", BindSessionID: created.ID, Principal: "session:test",
	}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("CreateQQBotAccount(pending) error = %v, want ErrInvalidInput", err)
	}
	if err := svc.CancelQQBotBindSession(ctx, "session:test", created.ID); err != nil {
		t.Fatalf("CancelQQBotBindSession() error = %v", err)
	}
	if _, err := svc.CreateQQBotAccount(ctx, service.QQBotAccountInput{
		Name: "canceled", BindSessionID: created.ID, Principal: "session:test",
	}); !errors.Is(err, service.ErrQQBotBindSessionExpired) {
		t.Fatalf("CreateQQBotAccount(canceled) error = %v, want ErrQQBotBindSessionExpired", err)
	}

	// Combining explicit secret with bind_session_id fails before consuming.
	validBindID := startSucceededBindSession(t, svc, bridge, "1000000001", "scan-secret")
	if _, err := svc.CreateQQBotAccount(ctx, service.QQBotAccountInput{
		Name: "combined", ClientSecret: "manual-secret", BindSessionID: validBindID, Principal: "session:test",
	}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("CreateQQBotAccount(combined) error = %v, want ErrInvalidInput", err)
	}
	if _, err := svc.CreateQQBotAccount(ctx, service.QQBotAccountInput{
		Name: "not-consumed", BindSessionID: validBindID, Principal: "session:test",
	}); err != nil {
		t.Fatalf("CreateQQBotAccount(after local validation failure) error = %v", err)
	}

	// A failed save (duplicate name) still consumes the one-time session.
	conflictBindID := startSucceededBindSession(t, svc, bridge, "1000000003", "conflict-secret")
	if _, err := svc.CreateQQBotAccount(ctx, service.QQBotAccountInput{
		Name: "not-consumed", BindSessionID: conflictBindID, Principal: "session:test",
	}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("CreateQQBotAccount(duplicate name) error = %v, want conflict", err)
	}
	if _, err := svc.CreateQQBotAccount(ctx, service.QQBotAccountInput{
		Name: "retry-after-conflict", BindSessionID: conflictBindID, Principal: "session:test",
	}); !errors.Is(err, service.ErrQQBotBindSessionExpired) {
		t.Fatalf("CreateQQBotAccount(reuse after failed save) error = %v, want ErrQQBotBindSessionExpired", err)
	}

	// Explicit app_id mismatch with the scanned credentials returns invalid input.
	mismatchBindID := startSucceededBindSession(t, svc, bridge, "1000000001", "scan-secret-2")
	if _, err := svc.CreateQQBotAccount(ctx, service.QQBotAccountInput{
		Name: "mismatch", AppID: "1099999999", BindSessionID: mismatchBindID, Principal: "session:test",
	}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("CreateQQBotAccount(app_id mismatch) error = %v, want ErrInvalidInput", err)
	}
}

func TestQQBotBindSessionServiceQRCodeAndBridgeUnavailable(t *testing.T) {
	svc, _, bridge := newQQBotBindService(t)
	ctx := t.Context()
	created, err := svc.CreateQQBotBindSession(ctx, "session:qr")
	if err != nil {
		t.Fatalf("CreateQQBotBindSession() error = %v", err)
	}
	svg, err := svc.QQBotBindSessionQRCode("session:qr", created.ID)
	if err != nil {
		t.Fatalf("QQBotBindSessionQRCode() error = %v", err)
	}
	if !strings.Contains(string(svg), "<svg") {
		t.Fatalf("QR code is not SVG: %s", svg)
	}
	if _, err := svc.QQBotBindSessionQRCode("session:other", created.ID); !errors.Is(err, service.ErrQQBotBindSessionExpired) {
		t.Fatalf("QQBotBindSessionQRCode(other principal) error = %v, want ErrQQBotBindSessionExpired", err)
	}

	bridge.mu.Lock()
	bridge.failCreate = true
	bridge.mu.Unlock()
	if _, err := svc.CreateQQBotBindSession(ctx, "session:bridge-error"); !errors.Is(err, service.ErrQQBotBridgeUnavailable) {
		t.Fatalf("CreateQQBotBindSession(bridge error) error = %v, want ErrQQBotBridgeUnavailable", err)
	}
}
