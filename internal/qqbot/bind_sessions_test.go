package qqbot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeBindBridge struct {
	mu         sync.Mutex
	nextID     int
	creates    int
	gets       int
	deletes    int
	gotIDs     []string
	deletedIDs []string
	getStatus  string
	qrURL      string
	appID      string
	secret     string
	expiresAt  time.Time
	failCreate bool
	getBlock   chan struct{}
	getStarted chan struct{}
}

func newFakeBindBridge() *fakeBindBridge {
	return &fakeBindBridge{
		getStatus: "pending",
		qrURL:     "https://q.qq.com/connect?task=1",
		appID:     "1000000001",
		secret:    "bind-bridge-secret",
		expiresAt: time.Now().UTC().Add(5 * time.Minute),
	}
}

func (f *fakeBindBridge) handler(w http.ResponseWriter, r *http.Request) {
	const prefix = "/internal/qqbot/bind-sessions"
	switch {
	case r.Method == http.MethodPost && r.URL.Path == prefix:
		f.mu.Lock()
		f.creates++
		if f.failCreate {
			f.mu.Unlock()
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"code":"platform_error","message":"bridge create failed"}}`))
			return
		}
		f.nextID++
		id := fmt.Sprintf("sess-%d", f.nextID)
		msg := map[string]any{
			"id":         id,
			"qr_url":     fmt.Sprintf("https://q.qq.com/connect?task=%d", f.nextID),
			"expires_at": f.expiresAt.UTC().Format(time.RFC3339Nano),
		}
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(msg)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, prefix+"/"):
		id := strings.TrimPrefix(r.URL.Path, prefix+"/")
		f.mu.Lock()
		f.gets++
		f.gotIDs = append(f.gotIDs, id)
		status := f.getStatus
		qrURL := f.qrURL
		appID := f.appID
		secret := f.secret
		expiresAt := f.expiresAt
		getBlock := f.getBlock
		getStarted := f.getStarted
		f.mu.Unlock()
		if getStarted != nil {
			select {
			case getStarted <- struct{}{}:
			default:
			}
		}
		if getBlock != nil {
			<-getBlock
		}
		if status == "expired" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"bind_session_expired","message":"expired"}}`))
			return
		}
		payload := map[string]any{"status": status}
		switch status {
		case "pending":
			payload["qr_url"] = qrURL
			payload["expires_at"] = expiresAt.UTC().Format(time.RFC3339Nano)
		case "succeeded":
			payload["app_id"] = appID
			payload["client_secret"] = secret
		case "failed":
			payload["error"] = "connector failed token=leak-token"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(payload)
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, prefix+"/"):
		id := strings.TrimPrefix(r.URL.Path, prefix+"/")
		f.mu.Lock()
		f.deletes++
		f.deletedIDs = append(f.deletedIDs, id)
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "not found", http.StatusNotFound)
	}
}

func TestBindSessionManagerCreatePollSuccessConsumeAndCancel(t *testing.T) {
	bridge := newFakeBindBridge()
	server := httptest.NewServer(http.HandlerFunc(bridge.handler))
	defer server.Close()
	client, err := NewClient(server.URL)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	manager := NewBindSessionManager(client, 5*time.Minute)
	manager.now = func() time.Time { return now }
	bridge.expiresAt = now.Add(5 * time.Minute)
	ctx := context.Background()

	created, err := manager.Create(ctx, "session:one")
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if created.ID != "sess-1" || created.QRURL != "https://q.qq.com/connect?task=1" ||
		!created.ExpiresAt.Equal(now.Add(5*time.Minute)) {
		t.Fatalf("Create() = %+v", created)
	}

	// Pending poll returns state without credentials.
	pending, err := manager.Poll(ctx, "session:one", created.ID)
	if err != nil {
		t.Fatalf("Poll(pending) error = %v", err)
	}
	if pending.Status != "pending" || pending.AppID != "" || pending.Error != "" {
		t.Fatalf("Poll(pending) = %+v", pending)
	}
	qr, err := manager.QRCode("session:one", created.ID)
	if err != nil {
		t.Fatalf("QRCode() error = %v", err)
	}
	if !strings.Contains(string(qr), "<svg") {
		t.Fatalf("QRCode() did not return SVG: %s", qr)
	}

	bridge.mu.Lock()
	bridge.getStatus = "succeeded"
	bridge.mu.Unlock()
	succeeded, err := manager.Poll(ctx, "session:one", created.ID)
	if err != nil {
		t.Fatalf("Poll(succeeded) error = %v", err)
	}
	if succeeded.Status != "succeeded" || succeeded.AppID != "1000000001" ||
		strings.Contains(succeeded.Error, bridge.secret) {
		t.Fatalf("Poll(succeeded) = %+v", succeeded)
	}
	bridge.mu.Lock()
	getsAfterSuccess := bridge.gets
	bridge.mu.Unlock()
	// Cached success is returned without calling the bridge again.
	again, err := manager.Poll(ctx, "session:one", created.ID)
	if err != nil || again.Status != "succeeded" || again.AppID != "1000000001" {
		t.Fatalf("Poll(cached) = %+v, %v", again, err)
	}
	bridge.mu.Lock()
	if bridge.gets != getsAfterSuccess {
		t.Fatalf("cached Poll called bridge again: gets %d -> %d", getsAfterSuccess, bridge.gets)
	}
	bridge.mu.Unlock()

	creds, err := manager.Consume("session:one", created.ID)
	if err != nil {
		t.Fatalf("Consume() error = %v", err)
	}
	if creds.AppID != "1000000001" || creds.ClientSecret != "bind-bridge-secret" {
		t.Fatalf("Consume() = %+v", creds)
	}
	bridge.mu.Lock()
	if bridge.deletes != 1 || len(bridge.deletedIDs) != 1 || bridge.deletedIDs[0] != created.ID {
		t.Fatalf("bridge deletes = %d %v, want DELETE %s", bridge.deletes, bridge.deletedIDs, created.ID)
	}
	bridge.mu.Unlock()
	if _, err := manager.Consume("session:one", created.ID); !errors.Is(err, ErrBindSessionExpired) {
		t.Fatalf("Consume(again) error = %v, want ErrBindSessionExpired", err)
	}

	// Cancel removes a pending session and calls bridge DELETE.
	second, err := manager.Create(ctx, "session:one")
	if err != nil {
		t.Fatalf("Create(second) error = %v", err)
	}
	if err := manager.Cancel(ctx, "session:one", second.ID); err != nil {
		t.Fatalf("Cancel() error = %v", err)
	}
	if _, err := manager.Poll(ctx, "session:one", second.ID); !errors.Is(err, ErrBindSessionExpired) {
		t.Fatalf("Poll(canceled) error = %v, want ErrBindSessionExpired", err)
	}
	bridge.mu.Lock()
	if bridge.deletedIDs[len(bridge.deletedIDs)-1] != second.ID {
		t.Fatalf("bridge deleted IDs = %v", bridge.deletedIDs)
	}
	bridge.mu.Unlock()
}

func TestBindSessionManagerPrincipalIsolationAndPerPrincipalLimit(t *testing.T) {
	bridge := newFakeBindBridge()
	server := httptest.NewServer(http.HandlerFunc(bridge.handler))
	defer server.Close()
	client, _ := NewClient(server.URL)
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	manager := NewBindSessionManager(client, 5*time.Minute)
	manager.now = func() time.Time { return now }
	bridge.expiresAt = now.Add(5 * time.Minute)
	ctx := context.Background()

	var created []BindSessionCreated
	for i := 0; i < maxBindSessionsPerPrincipal; i++ {
		item, err := manager.Create(ctx, "session:a")
		if err != nil {
			t.Fatalf("Create(%d) error = %v", i, err)
		}
		created = append(created, item)
		now = now.Add(time.Second)
	}
	if _, err := manager.Poll(ctx, "session:other", created[0].ID); !errors.Is(err, ErrBindSessionExpired) {
		t.Fatalf("Poll(other principal) error = %v, want ErrBindSessionExpired", err)
	}
	if _, err := manager.QRCode("session:other", created[0].ID); !errors.Is(err, ErrBindSessionExpired) {
		t.Fatalf("QRCode(other principal) error = %v, want ErrBindSessionExpired", err)
	}
	if _, err := manager.Consume("session:other", created[0].ID); !errors.Is(err, ErrBindSessionExpired) {
		t.Fatalf("Consume(other principal) error = %v, want ErrBindSessionExpired", err)
	}

	// Creating a fourth session for the same principal evicts the oldest one.
	bridge.mu.Lock()
	bridge.expiresAt = now.Add(5 * time.Minute)
	bridge.mu.Unlock()
	fourth, err := manager.Create(ctx, "session:a")
	if err != nil {
		t.Fatalf("Create(fourth) error = %v", err)
	}
	if _, err := manager.Poll(ctx, "session:a", created[0].ID); !errors.Is(err, ErrBindSessionExpired) {
		t.Fatalf("Poll(evicted oldest) error = %v, want ErrBindSessionExpired", err)
	}
	if _, err := manager.Poll(ctx, "session:a", fourth.ID); err != nil {
		t.Fatalf("Poll(fourth) error = %v", err)
	}
	bridge.mu.Lock()
	defer bridge.mu.Unlock()
	if len(bridge.deletedIDs) == 0 || bridge.deletedIDs[0] != created[0].ID {
		t.Fatalf("bridge deletes = %v, want oldest %s first", bridge.deletedIDs, created[0].ID)
	}
}

func TestBindSessionManagerExpiryBridgeErrorsAndFailure(t *testing.T) {
	bridge := newFakeBindBridge()
	server := httptest.NewServer(http.HandlerFunc(bridge.handler))
	defer server.Close()
	client, _ := NewClient(server.URL)
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	manager := NewBindSessionManager(client, 5*time.Minute)
	manager.now = func() time.Time { return now }
	bridge.expiresAt = now.Add(5 * time.Minute)
	ctx := context.Background()

	created, err := manager.Create(ctx, "session:one")
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	now = now.Add(6 * time.Minute)
	if _, err := manager.Poll(ctx, "session:one", created.ID); !errors.Is(err, ErrBindSessionExpired) {
		t.Fatalf("Poll(expired local) error = %v, want ErrBindSessionExpired", err)
	}
	if _, err := manager.QRCode("session:one", created.ID); !errors.Is(err, ErrBindSessionExpired) {
		t.Fatalf("QRCode(expired local) error = %v, want ErrBindSessionExpired", err)
	}

	// Bridge-side expiry is mapped to the local expired sentinel.
	now = time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	bridge.expiresAt = now.Add(5 * time.Minute)
	expired, err := manager.Create(ctx, "session:one")
	if err != nil {
		t.Fatalf("Create(expired bridge) error = %v", err)
	}
	bridge.mu.Lock()
	bridge.getStatus = "expired"
	bridge.mu.Unlock()
	if _, err := manager.Poll(ctx, "session:one", expired.ID); !errors.Is(err, ErrBindSessionExpired) {
		t.Fatalf("Poll(bridge expired) error = %v, want ErrBindSessionExpired", err)
	}

	bridge.mu.Lock()
	bridge.getStatus = "failed"
	bridge.mu.Unlock()
	failed, err := manager.Create(ctx, "session:one")
	if err != nil {
		t.Fatalf("Create(failed) error = %v", err)
	}
	result, err := manager.Poll(ctx, "session:one", failed.ID)
	if err != nil {
		t.Fatalf("Poll(failed status) error = %v", err)
	}
	if result.Status != "failed" || result.Error == "" || strings.Contains(result.Error, "leak-token") {
		t.Fatalf("Poll(failed) = %+v", result)
	}
	if _, err := manager.Consume("session:one", failed.ID); !errors.Is(err, ErrBindSessionNotReady) {
		t.Fatalf("Consume(failed) error = %v, want ErrBindSessionNotReady", err)
	}

	// Queued successful result is cached even after the bridge reports expiry.
	now = time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	bridge.mu.Lock()
	bridge.getStatus = "succeeded"
	bridge.expiresAt = now.Add(5 * time.Minute)
	bridge.mu.Unlock()
	cached, err := manager.Create(ctx, "session:one")
	if err != nil {
		t.Fatalf("Create(cached) error = %v", err)
	}
	if _, err := manager.Poll(ctx, "session:one", cached.ID); err != nil {
		t.Fatalf("Poll(cached success) error = %v", err)
	}
	if _, err := manager.Consume("session:one", cached.ID); err != nil {
		t.Fatalf("Consume(cached success) error = %v", err)
	}
}

func TestBindSessionManagerPollRefreshesQRRevision(t *testing.T) {
	bridge := newFakeBindBridge()
	server := httptest.NewServer(http.HandlerFunc(bridge.handler))
	defer server.Close()
	client, _ := NewClient(server.URL)
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	manager := NewBindSessionManager(client, 5*time.Minute)
	manager.now = func() time.Time { return now }
	bridge.expiresAt = now.Add(5 * time.Minute)
	created, err := manager.Create(context.Background(), "session:one")
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	first, err := manager.Poll(context.Background(), "session:one", created.ID)
	if err != nil {
		t.Fatalf("Poll(first) error = %v", err)
	}
	if first.QRRevision != "1" {
		t.Fatalf("first QRRevision = %q, want 1", first.QRRevision)
	}
	qrBefore, err := manager.QRCode("session:one", created.ID)
	if err != nil {
		t.Fatalf("QRCode(before refresh) error = %v", err)
	}
	bridge.mu.Lock()
	bridge.qrURL = "https://q.qq.com/connect?task=rotated"
	bridge.mu.Unlock()
	second, err := manager.Poll(context.Background(), "session:one", created.ID)
	if err != nil {
		t.Fatalf("Poll(second) error = %v", err)
	}
	if second.QRRevision != "2" {
		t.Fatalf("second QRRevision = %q, want 2", second.QRRevision)
	}
	qrAfter, err := manager.QRCode("session:one", created.ID)
	if err != nil {
		t.Fatalf("QRCode(after refresh) error = %v", err)
	}
	if string(qrBefore) == string(qrAfter) {
		t.Fatal("QR SVG did not change after QR URL rotation")
	}
}

func TestBindSessionManagerPollReleasesLockDuringBridgeCall(t *testing.T) {
	bridge := newFakeBindBridge()
	bridge.getBlock = make(chan struct{})
	bridge.getStarted = make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(bridge.handler))
	defer server.Close()
	client, _ := NewClient(server.URL)
	manager := NewBindSessionManager(client, 5*time.Minute)
	ctx := context.Background()
	first, err := manager.Create(ctx, "session:a")
	if err != nil {
		t.Fatalf("Create(first) error = %v", err)
	}

	pollDone := make(chan error, 1)
	go func() {
		_, pollErr := manager.Poll(ctx, "session:a", first.ID)
		pollDone <- pollErr
	}()
	select {
	case <-bridge.getStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("Poll did not reach bridge GET")
	}

	// A slow poll for one principal must not block another principal's create.
	createDone := make(chan error, 1)
	go func() {
		_, createErr := manager.Create(ctx, "session:b")
		createDone <- createErr
	}()
	select {
	case err := <-createDone:
		if err != nil {
			t.Fatalf("Create(other principal) error = %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Create(other principal) blocked behind an in-flight Poll")
	}

	// A concurrent Poll of the same session waits for the in-flight result
	// instead of issuing a duplicate bridge GET.
	secondPollDone := make(chan error, 1)
	go func() {
		result, pollErr := manager.Poll(ctx, "session:a", first.ID)
		if pollErr == nil && result.Status != "pending" {
			pollErr = fmt.Errorf("status = %q, want pending", result.Status)
		}
		secondPollDone <- pollErr
	}()
	time.Sleep(30 * time.Millisecond)
	bridge.mu.Lock()
	getsWhileBlocked := bridge.gets
	bridge.mu.Unlock()
	if getsWhileBlocked != 1 {
		t.Fatalf("bridge GET count while first poll blocked = %d, want 1", getsWhileBlocked)
	}
	close(bridge.getBlock)
	for name, done := range map[string]chan error{"first poll": pollDone, "second poll": secondPollDone} {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("%s error = %v", name, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s did not finish after bridge release", name)
		}
	}
}

func TestBindSessionManagerConcurrentCreatesRespectPrincipalLimit(t *testing.T) {
	bridge := newFakeBindBridge()
	ctx := context.Background()
	// Hold the bridge POST briefly so concurrent callers overlap in time.
	slowBridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(20 * time.Millisecond)
		bridge.handler(w, r)
	}))
	defer slowBridge.Close()
	slowClient, _ := NewClient(slowBridge.URL)
	manager := NewBindSessionManager(slowClient, 5*time.Minute)

	const total = 6
	results := make(chan error, total)
	for i := 0; i < total; i++ {
		go func() {
			_, err := manager.Create(ctx, "session:same")
			results <- err
		}()
	}
	for i := 0; i < total; i++ {
		select {
		case err := <-results:
			if err != nil {
				t.Fatalf("Create(%d) error = %v", i, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("concurrent Create did not finish")
		}
	}
	manager.mu.Lock()
	live := len(manager.sessions)
	manager.mu.Unlock()
	if live != maxBindSessionsPerPrincipal {
		t.Fatalf("live bind sessions for one principal = %d, want %d", live, maxBindSessionsPerPrincipal)
	}
	if _, err := manager.Poll(ctx, "session:same", "sess-1"); !errors.Is(err, ErrBindSessionExpired) {
		t.Fatalf("Poll(oldest evicted) error = %v, want ErrBindSessionExpired", err)
	}
}

func TestBindSessionManagerCreateBridgeFailureDoesNotLeakSecret(t *testing.T) {
	bridge := newFakeBindBridge()
	bridge.failCreate = true
	server := httptest.NewServer(http.HandlerFunc(bridge.handler))
	defer server.Close()
	client, _ := NewClient(server.URL)
	manager := NewBindSessionManager(client, 5*time.Minute)
	if _, err := manager.Create(context.Background(), "session:one"); err == nil {
		t.Fatal("Create() error = nil when bridge failed")
	} else if strings.Contains(err.Error(), "bind-bridge-secret") {
		t.Fatalf("Create() error leaked secret: %v", err)
	}
}
