package qqbot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"notify-hub/internal/channel"
	"notify-hub/internal/model"
)

type fakeQQBotAccounts struct {
	accounts map[string]*model.QQBotAccount
}

func (f *fakeQQBotAccounts) GetQQBotAccount(_ context.Context, id string) (*model.QQBotAccount, error) {
	account, ok := f.accounts[id]
	if !ok {
		return nil, errors.New("account missing")
	}
	copy := *account
	return &copy, nil
}

type fakeResyncer struct {
	mu    sync.Mutex
	calls []string
}

func (f *fakeResyncer) SyncAccount(_ context.Context, accountID string, sandbox bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, AccountKey(accountID, sandbox))
	return nil
}

func (f *fakeResyncer) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func TestSenderPayloadAndTimeoutBudget(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/qqbot/send" {
			t.Errorf("path = %q", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"sent"}`))
	}))
	defer server.Close()
	client, _ := NewClient(server.URL)
	sender := &Sender{
		Accounts: &fakeQQBotAccounts{accounts: map[string]*model.QQBotAccount{
			"acct-1": {ID: "acct-1", AppID: "1000000001", ClientSecret: "account-secret"},
		}},
		Client:   client,
		Resyncer: &fakeResyncer{},
	}
	raw := json.RawMessage(`{"account_id":"acct-1","target_type":"group","target_id":"group-openid","sandbox":true,"timeout_seconds":2}`)
	err := sender.Send(context.Background(), raw, channel.Message{Title: "deploy", Content: "line one\nline two"})
	if err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if body["account_key"] != "acct-1:true" || body["target_type"] != "group" ||
		body["target_id"] != "group-openid" || body["text"] != "deploy\nline one\nline two" ||
		body["timeout_seconds"] != float64(2) {
		t.Fatalf("send body = %+v", body)
	}
}

func TestSenderUsesTimeoutPlusOneSecondContextBudget(t *testing.T) {
	client, err := NewClient("http://bridge.test")
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	var (
		hasDeadline bool
		remaining   time.Duration
	)
	client.http.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if deadline, ok := req.Context().Deadline(); ok {
			hasDeadline = true
			remaining = time.Until(deadline)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"status":"sent"}`)),
			Request:    req,
		}, nil
	})
	sender := &Sender{
		Accounts: &fakeQQBotAccounts{accounts: map[string]*model.QQBotAccount{
			"acct-1": {ID: "acct-1", AppID: "1000000001", ClientSecret: "account-secret"},
		}},
		Client: client,
	}
	raw := json.RawMessage(`{"account_id":"acct-1","target_type":"group","target_id":"group-openid","timeout_seconds":2}`)
	if err := sender.Send(context.Background(), raw, channel.Message{Title: "t", Content: "body"}); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if !hasDeadline {
		t.Fatal("bridge request had no deadline")
	}
	if remaining <= 0 || remaining > 3100*time.Millisecond {
		t.Fatalf("bridge request deadline remaining = %s, want <= timeout+1s", remaining)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestSenderRejectsOversizedTextWithoutTruncation(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	client, _ := NewClient(server.URL)
	sender := &Sender{
		Accounts: &fakeQQBotAccounts{accounts: map[string]*model.QQBotAccount{
			"acct-1": {ID: "acct-1", AppID: "1000000001", ClientSecret: "account-secret"},
		}},
		Client: client,
	}
	raw := json.RawMessage(`{"account_id":"acct-1","target_type":"c2c","target_id":"user-openid","timeout_seconds":5}`)

	// "t\n" + 4998 = 5000 UTF-16 code units, the exact boundary from Task 0.
	if err := sender.Send(context.Background(), raw, channel.Message{
		Title: "t", Content: strings.Repeat("a", 4998),
	}); err != nil {
		t.Fatalf("Send(5000 units) error = %v", err)
	}
	err := sender.Send(context.Background(), raw, channel.Message{
		Title: "t", Content: strings.Repeat("a", 4999),
	})
	if err == nil || !strings.Contains(err.Error(), "5000") {
		t.Fatalf("Send(5001 units) error = %v, want length error", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("bridge calls = %d, want 1", calls.Load())
	}
}

func TestSenderResyncRetriesAccountUnavailableOnce(t *testing.T) {
	for _, tc := range []struct {
		name         string
		responses    []int
		wantErr      bool
		wantCalls    int32
		wantResync   int
		responseCode string
		responseMsg  string
	}{
		{name: "recovers after resync", responses: []int{http.StatusServiceUnavailable, http.StatusOK}, wantErr: false, wantCalls: 2, wantResync: 1, responseCode: "account_unavailable", responseMsg: "not synced"},
		{name: "fails after one retry", responses: []int{http.StatusServiceUnavailable, http.StatusServiceUnavailable}, wantErr: true, wantCalls: 2, wantResync: 1, responseCode: "account_unavailable", responseMsg: "not synced"},
		{name: "platform error does not resync", responses: []int{http.StatusBadGateway}, wantErr: true, wantCalls: 1, wantResync: 0, responseCode: "platform_error", responseMsg: "rejected"},
		{name: "bridge timeout does not resync", responses: []int{http.StatusGatewayTimeout}, wantErr: true, wantCalls: 1, wantResync: 0, responseCode: "bridge_timeout", responseMsg: "timed out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				index := int(calls.Add(1)) - 1
				status := tc.responses[index]
				if index >= len(tc.responses) {
					status = tc.responses[len(tc.responses)-1]
				}
				w.WriteHeader(status)
				if status != http.StatusOK {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"error": map[string]string{"code": tc.responseCode, "message": tc.responseMsg},
					})
				}
			}))
			defer server.Close()
			client, _ := NewClient(server.URL)
			resyncer := &fakeResyncer{}
			sender := &Sender{
				Accounts: &fakeQQBotAccounts{accounts: map[string]*model.QQBotAccount{
					"acct-1": {ID: "acct-1", AppID: "1000000001", ClientSecret: "account-secret"},
				}},
				Client: client, Resyncer: resyncer,
			}
			raw := json.RawMessage(`{"account_id":"acct-1","target_type":"c2c","target_id":"user-openid","timeout_seconds":5}`)
			err := sender.Send(context.Background(), raw, channel.Message{Title: "t", Content: "body"})
			if tc.wantErr && err == nil {
				t.Fatal("Send() error = nil, want error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("Send() error = %v", err)
			}
			if calls.Load() != tc.wantCalls {
				t.Fatalf("bridge calls = %d, want %d", calls.Load(), tc.wantCalls)
			}
			if resyncer.count() != tc.wantResync {
				t.Fatalf("resync calls = %d, want %d", resyncer.count(), tc.wantResync)
			}
		})
	}
}

func TestSenderRedactsSecretTextAndTokensInErrors(t *testing.T) {
	text := "body-secret-value"
	secret := "account-secret-value"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":{"code":"platform_error","message":"failed ` + text + ` with ` + secret + ` access_token=token123456"}}`))
	}))
	defer server.Close()
	client, _ := NewClient(server.URL)
	sender := &Sender{
		Accounts: &fakeQQBotAccounts{accounts: map[string]*model.QQBotAccount{
			"acct-1": {ID: "acct-1", AppID: "1000000001", ClientSecret: secret},
		}},
		Client: client,
	}
	raw := json.RawMessage(`{"account_id":"acct-1","target_type":"c2c","target_id":"user-openid","timeout_seconds":5}`)
	err := sender.Send(context.Background(), raw, channel.Message{Title: "t", Content: text})
	if err == nil {
		t.Fatal("Send() error = nil")
	}
	message := err.Error()
	for _, leak := range []string{secret, text, "token123456"} {
		if strings.Contains(message, leak) {
			t.Fatalf("Send error leaked %q: %q", leak, message)
		}
	}
	if len(message) > maxErrorBytes {
		t.Fatalf("Send error too long: %d, want <= %d", len(message), maxErrorBytes)
	}
}
