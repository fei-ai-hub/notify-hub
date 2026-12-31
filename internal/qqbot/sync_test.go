package qqbot

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"notify-hub/internal/model"
	"notify-hub/internal/store"
)

type bridgeRecorder struct {
	mu             sync.Mutex
	putAttempts    map[string]int
	putSuccess     map[string]int
	deleteAttempts map[string]int
	deleteSuccess  map[string]int
	lastBodies     map[string]map[string]any
	failPut        map[string]bool
	failDelete     map[string]bool
}

func newBridgeRecorder() *bridgeRecorder {
	return &bridgeRecorder{
		putAttempts:    make(map[string]int),
		putSuccess:     make(map[string]int),
		deleteAttempts: make(map[string]int),
		deleteSuccess:  make(map[string]int),
		lastBodies:     make(map[string]map[string]any),
		failPut:        make(map[string]bool),
		failDelete:     make(map[string]bool),
	}
}

func (b *bridgeRecorder) handler(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		const prefix = "/internal/qqbot/accounts/"
		if !strings.HasPrefix(r.URL.Path, prefix) {
			t.Errorf("unexpected bridge path %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		key := strings.TrimPrefix(r.URL.Path, prefix)
		switch r.Method {
		case http.MethodPut:
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode PUT body: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			b.mu.Lock()
			b.putAttempts[key]++
			b.lastBodies[key] = body
			fail := b.failPut[key]
			b.mu.Unlock()
			if fail {
				w.WriteHeader(http.StatusServiceUnavailable)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{
					"code": "platform_error", "message": "bridge rejected " + body["client_secret"].(string),
				}})
				return
			}
			b.mu.Lock()
			b.putSuccess[key]++
			b.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case http.MethodDelete:
			b.mu.Lock()
			b.deleteAttempts[key]++
			fail := b.failDelete[key]
			b.mu.Unlock()
			if fail {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = io.WriteString(w, `{"error":{"code":"bridge_busy","message":"busy"}}`)
				return
			}
			b.mu.Lock()
			b.deleteSuccess[key]++
			b.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected method %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}
}

func newSyncStore(t *testing.T) *store.SQLiteStore {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "sync.db"), []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func seedSyncAccount(t *testing.T, st *store.SQLiteStore, id, name, appID, secret string) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := st.CreateQQBotAccount(t.Context(), &model.QQBotAccount{
		ID: id, Name: name, AppID: appID, ClientSecret: secret, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed account %s: %v", id, err)
	}
}

func seedSyncChannel(t *testing.T, st *store.SQLiteStore, id, name, accountID string, sandbox, enabled bool) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	config, _ := json.Marshal(map[string]any{
		"account_id": accountID, "target_type": "group", "target_id": "group-openid", "sandbox": sandbox,
	})
	if err := st.CreateChannel(t.Context(), &model.Channel{
		ID: id, Name: name, Type: model.ChannelTypeQQBot, Enabled: enabled,
		Config: config, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed channel %s: %v", id, err)
	}
}

func keysOf(recorder *bridgeRecorder, attempts map[string]int) []string {
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	keys := make([]string, 0, len(attempts))
	for key, count := range attempts {
		if count > 0 {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

func TestSyncerReconcileSyncsReferencedAccountsAndDeletesReleasedKeys(t *testing.T) {
	st := newSyncStore(t)
	ctx := t.Context()
	seedSyncAccount(t, st, "acct-a", "a", "1000000001", "secret-a")
	seedSyncAccount(t, st, "acct-b", "b", "1000000002", "secret-b")
	seedSyncChannel(t, st, "ch-prod", "prod", "acct-a", false, true)
	seedSyncChannel(t, st, "ch-sandbox", "sandbox", "acct-a", true, false)

	recorder := newBridgeRecorder()
	server := httptest.NewServer(recorder.handler(t))
	defer server.Close()
	client, _ := NewClient(server.URL)
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	syncer := NewSyncer(st, client, logger, time.Hour)

	if err := syncer.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	gotKeys := keysOf(recorder, recorder.putAttempts)
	if strings.Join(gotKeys, ",") != "acct-a:false,acct-a:true" {
		t.Fatalf("PUT keys = %v, want only referenced prod/sandbox keys", gotKeys)
	}
	recorder.mu.Lock()
	for key, wantSandbox := range map[string]bool{"acct-a:false": false, "acct-a:true": true} {
		body := recorder.lastBodies[key]
		if body["app_id"] != "1000000001" || body["client_secret"] != "secret-a" {
			t.Fatalf("PUT body %s = %+v", key, body)
		}
		if sandbox, ok := body["sandbox"].(bool); !ok || sandbox != wantSandbox {
			t.Fatalf("PUT body %s explicit sandbox = %v, want %v", key, body["sandbox"], wantSandbox)
		}
	}
	recorder.mu.Unlock()
	if strings.Contains(logs.String(), "secret-a") || strings.Contains(logs.String(), "secret-b") {
		t.Fatalf("sync logs leaked secret: %s", logs.String())
	}

	// Updating the secret re-syncs both keys with the new secret.
	account, err := st.GetQQBotAccount(ctx, "acct-a")
	if err != nil {
		t.Fatalf("get account: %v", err)
	}
	account.ClientSecret = "secret-a-rotated"
	account.UpdatedAt = time.Now().UTC()
	if err := st.UpdateQQBotAccount(ctx, account); err != nil {
		t.Fatalf("update account: %v", err)
	}
	if err := syncer.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile(after rotation) error = %v", err)
	}
	recorder.mu.Lock()
	if recorder.putSuccess["acct-a:false"] != 2 || recorder.putSuccess["acct-a:true"] != 2 ||
		recorder.lastBodies["acct-a:false"]["client_secret"] != "secret-a-rotated" {
		t.Fatalf("rotation PUTs = %+v bodies=%+v", recorder.putSuccess, recorder.lastBodies)
	}
	recorder.mu.Unlock()

	// Removing all references deletes both runtime keys.
	if err := st.DeleteChannel(ctx, "ch-prod"); err != nil {
		t.Fatalf("delete prod channel: %v", err)
	}
	if err := st.DeleteChannel(ctx, "ch-sandbox"); err != nil {
		t.Fatalf("delete sandbox channel: %v", err)
	}
	if err := syncer.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile(after release) error = %v", err)
	}
	deleteKeys := keysOf(recorder, recorder.deleteSuccess)
	if strings.Join(deleteKeys, ",") != "acct-a:false,acct-a:true" {
		t.Fatalf("DELETE keys = %v", deleteKeys)
	}
}

func TestSyncerReconcileRetriesFailedPutAndDelete(t *testing.T) {
	st := newSyncStore(t)
	ctx := t.Context()
	seedSyncAccount(t, st, "acct-a", "a", "1000000001", "secret-a")
	seedSyncChannel(t, st, "ch-prod", "prod", "acct-a", false, true)
	seedSyncChannel(t, st, "ch-sandbox", "sandbox", "acct-a", true, true)

	recorder := newBridgeRecorder()
	recorder.failPut["acct-a:true"] = true
	server := httptest.NewServer(recorder.handler(t))
	defer server.Close()
	client, _ := NewClient(server.URL)
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	syncer := NewSyncer(st, client, logger, time.Hour)

	if err := syncer.Reconcile(ctx); err == nil {
		t.Fatal("Reconcile() error = nil when one PUT failed")
	}
	recorder.mu.Lock()
	if recorder.putSuccess["acct-a:false"] != 1 || recorder.putSuccess["acct-a:true"] != 0 {
		t.Fatalf("partial PUT successes = %+v", recorder.putSuccess)
	}
	recorder.mu.Unlock()
	if strings.Contains(logs.String(), "secret-a") {
		t.Fatalf("sync failure log leaked secret: %s", logs.String())
	}

	recorder.mu.Lock()
	recorder.failPut["acct-a:true"] = false
	recorder.failDelete["acct-a:false"] = true
	recorder.mu.Unlock()
	if err := syncer.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile(retry PUT) error = %v", err)
	}
	recorder.mu.Lock()
	if recorder.putSuccess["acct-a:true"] != 1 {
		t.Fatalf("retry PUT successes = %+v", recorder.putSuccess)
	}
	recorder.mu.Unlock()

	if err := st.DeleteChannel(ctx, "ch-prod"); err != nil {
		t.Fatalf("delete prod channel: %v", err)
	}
	if err := syncer.Reconcile(ctx); err == nil {
		t.Fatal("Reconcile() error = nil when DELETE failed")
	}
	recorder.mu.Lock()
	if recorder.deleteSuccess["acct-a:false"] != 0 || recorder.deleteAttempts["acct-a:false"] != 1 {
		t.Fatalf("delete failure counters = %+v", recorder.deleteAttempts)
	}
	recorder.failDelete["acct-a:false"] = false
	recorder.mu.Unlock()
	if err := syncer.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile(retry DELETE) error = %v", err)
	}
	recorder.mu.Lock()
	if recorder.deleteSuccess["acct-a:false"] != 1 {
		t.Fatalf("retry DELETE successes = %+v", recorder.deleteSuccess)
	}
	recorder.mu.Unlock()
}

func TestSyncerReconcileRetriesFailedDeleteAfterNotifyHubRestart(t *testing.T) {
	st := newSyncStore(t)
	ctx := t.Context()
	seedSyncAccount(t, st, "acct-a", "a", "1000000001", "secret-a")
	seedSyncChannel(t, st, "ch-prod", "prod", "acct-a", false, true)

	recorder := newBridgeRecorder()
	server := httptest.NewServer(recorder.handler(t))
	defer server.Close()
	client, _ := NewClient(server.URL)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	syncer := NewSyncer(st, client, logger, time.Hour)

	if err := syncer.Reconcile(ctx); err != nil {
		t.Fatalf("initial Reconcile() error = %v", err)
	}
	if err := st.DeleteChannel(ctx, "ch-prod"); err != nil {
		t.Fatalf("delete channel: %v", err)
	}
	recorder.mu.Lock()
	recorder.failDelete["acct-a:false"] = true
	recorder.mu.Unlock()
	if err := syncer.Reconcile(ctx); err == nil {
		t.Fatal("Reconcile() error = nil when DELETE failed")
	}

	// A new process loses in-memory state and must resume the persisted cleanup.
	restarted := NewSyncer(st, client, logger, time.Hour)
	recorder.mu.Lock()
	recorder.failDelete["acct-a:false"] = false
	recorder.mu.Unlock()
	if err := restarted.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile(after notify-hub restart) error = %v", err)
	}
	recorder.mu.Lock()
	if recorder.deleteSuccess["acct-a:false"] != 1 {
		t.Fatalf("DELETE successes after notify-hub restart = %+v", recorder.deleteSuccess)
	}
	attemptsAfterSuccess := recorder.deleteAttempts["acct-a:false"]
	recorder.mu.Unlock()

	if err := restarted.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile(after successful cleanup) error = %v", err)
	}
	recorder.mu.Lock()
	if recorder.deleteAttempts["acct-a:false"] != attemptsAfterSuccess {
		t.Fatalf("completed cleanup was repeated: attempts = %d, want %d",
			recorder.deleteAttempts["acct-a:false"], attemptsAfterSuccess)
	}
	recorder.mu.Unlock()
}

func TestSyncerReconcileReputsAccountsAfterBridgeRestart(t *testing.T) {
	st := newSyncStore(t)
	ctx := t.Context()
	seedSyncAccount(t, st, "acct-a", "a", "1000000001", "secret-a")
	seedSyncChannel(t, st, "ch-prod", "prod", "acct-a", false, true)
	recorder := newBridgeRecorder()
	server := httptest.NewServer(recorder.handler(t))
	defer server.Close()
	client, _ := NewClient(server.URL)
	syncer := NewSyncer(st, client, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Hour)

	if err := syncer.Reconcile(ctx); err != nil {
		t.Fatalf("initial Reconcile() error = %v", err)
	}
	// Simulate bot-bridge restart losing all in-memory accounts.
	recorder.mu.Lock()
	recorder.putAttempts = make(map[string]int)
	recorder.putSuccess = make(map[string]int)
	recorder.deleteAttempts = make(map[string]int)
	recorder.deleteSuccess = make(map[string]int)
	recorder.lastBodies = make(map[string]map[string]any)
	recorder.mu.Unlock()

	if err := syncer.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile(after bridge restart) error = %v", err)
	}
	recorder.mu.Lock()
	restartedPuts := recorder.putSuccess["acct-a:false"]
	recorder.mu.Unlock()
	if restartedPuts != 1 {
		t.Fatalf("reconcile after bridge restart PUT count = %d, want 1", restartedPuts)
	}
}

func TestSyncerSyncAccountHonorsCancellationDuringSlowReconcile(t *testing.T) {
	st := newSyncStore(t)
	seedSyncAccount(t, st, "acct-a", "a", "1000000001", "secret-a")
	seedSyncChannel(t, st, "ch-prod", "prod", "acct-a", false, true)

	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		<-release
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	client, _ := NewClient(server.URL)
	syncer := NewSyncer(st, client, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Hour)

	reconcileDone := make(chan error, 1)
	go func() { reconcileDone <- syncer.Reconcile(context.Background()) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("Reconcile did not start PUT")
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	syncDone := make(chan error, 1)
	go func() { syncDone <- syncer.SyncAccount(canceledCtx, "acct-a", true) }()
	select {
	case err := <-syncDone:
		if err == nil {
			close(release)
			t.Fatal("SyncAccount with canceled context returned nil")
		}
	case <-time.After(300 * time.Millisecond):
		close(release)
		t.Fatal("SyncAccount blocked behind Reconcile instead of honoring context cancellation")
	}
	close(release)
	select {
	case <-reconcileDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Reconcile did not finish after release")
	}
}

func TestSyncerReconcileActivatesBoundAccountTemporarily(t *testing.T) {
	st := newSyncStore(t)
	ctx := t.Context()
	seedSyncAccount(t, st, "acct-bound", "bound", "1000000009", "secret-bound")
	recorder := newBridgeRecorder()
	server := httptest.NewServer(recorder.handler(t))
	defer server.Close()
	client, _ := NewClient(server.URL)
	syncer := NewSyncer(st, client, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Hour)
	now := time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC)
	syncer.now = func() time.Time { return now }

	// A newly QR-bound account has no channel reference yet, but must connect
	// so the mobile QQ connect page can observe the bot online.
	syncer.ActivateBoundAccount("acct-bound")
	if err := syncer.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile(activation) error = %v", err)
	}
	putKeys := keysOf(recorder, recorder.putAttempts)
	if strings.Join(putKeys, ",") != "acct-bound:false" {
		t.Fatalf("PUT keys = %v, want acct-bound:false", putKeys)
	}
	recorder.mu.Lock()
	body := recorder.lastBodies["acct-bound:false"]
	if body["app_id"] != "1000000009" || body["client_secret"] != "secret-bound" || body["sandbox"] != false {
		t.Fatalf("PUT body = %+v", body)
	}
	recorder.mu.Unlock()

	// Still within the activation window: keep the connection and never delete.
	now = now.Add(boundAccountActivationTTL - time.Second)
	if err := syncer.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile(within activation) error = %v", err)
	}
	if deleteKeys := keysOf(recorder, recorder.deleteAttempts); len(deleteKeys) != 0 {
		t.Fatalf("unexpected DELETE within activation window: %v", deleteKeys)
	}

	// After expiry, an unreferenced account is removed from bot-bridge.
	now = now.Add(2 * time.Second)
	if err := syncer.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile(after activation expiry) error = %v", err)
	}
	deleteKeys := keysOf(recorder, recorder.deleteSuccess)
	if strings.Join(deleteKeys, ",") != "acct-bound:false" {
		t.Fatalf("DELETE keys = %v, want acct-bound:false", deleteKeys)
	}

	recorder.mu.Lock()
	putsAfterDelete := recorder.putAttempts["acct-bound:false"]
	deletesAfterDelete := recorder.deleteAttempts["acct-bound:false"]
	recorder.mu.Unlock()
	now = now.Add(time.Minute)
	if err := syncer.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile(after cleanup) error = %v", err)
	}
	recorder.mu.Lock()
	if recorder.putAttempts["acct-bound:false"] != putsAfterDelete ||
		recorder.deleteAttempts["acct-bound:false"] != deletesAfterDelete {
		t.Fatalf("expired activation retried: put %d->%d delete %d->%d",
			putsAfterDelete, recorder.putAttempts["acct-bound:false"],
			deletesAfterDelete, recorder.deleteAttempts["acct-bound:false"])
	}
	recorder.mu.Unlock()
}

func TestSyncerSyncAccountAndTriggerDoesNotBlock(t *testing.T) {
	st := newSyncStore(t)
	ctx := t.Context()
	seedSyncAccount(t, st, "acct-a", "a", "1000000001", "secret-a")
	recorder := newBridgeRecorder()
	server := httptest.NewServer(recorder.handler(t))
	defer server.Close()
	client, _ := NewClient(server.URL)
	syncer := NewSyncer(st, client, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Hour)

	for i := 0; i < 100; i++ {
		syncer.Trigger()
	}
	if err := syncer.SyncAccount(ctx, "acct-a", true); err != nil {
		t.Fatalf("SyncAccount() error = %v", err)
	}
	recorder.mu.Lock()
	if recorder.putSuccess["acct-a:true"] != 1 {
		t.Fatalf("SyncAccount PUT successes = %+v", recorder.putSuccess)
	}
	recorder.mu.Unlock()
}

func TestSyncerRunReconcilesAndReadyUnaffectedByBridgeFailure(t *testing.T) {
	st := newSyncStore(t)
	seedSyncAccount(t, st, "acct-a", "a", "1000000001", "secret-a")
	seedSyncChannel(t, st, "ch-prod", "prod", "acct-a", false, true)

	recorder := newBridgeRecorder()
	recorder.failPut["acct-a:false"] = true
	server := httptest.NewServer(recorder.handler(t))
	defer server.Close()
	client, _ := NewClient(server.URL)
	syncer := NewSyncer(st, client, slog.New(slog.NewTextHandler(io.Discard, nil)), 20*time.Millisecond)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		syncer.Run(ctx)
		close(done)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		recorder.mu.Lock()
		attempts := recorder.putAttempts["acct-a:false"]
		recorder.mu.Unlock()
		if attempts >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Run did not attempt initial reconcile")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := st.Ping(t.Context()); err != nil {
		t.Fatalf("store ping affected by sync failure: %v", err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop after context cancellation")
	}
}
