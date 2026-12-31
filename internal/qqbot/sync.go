package qqbot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"notify-hub/internal/channel"
	"notify-hub/internal/model"
	"notify-hub/internal/store"
)

const (
	defaultSyncInterval       = 30 * time.Second
	bridgeCallTimeout         = 10 * time.Second
	boundAccountActivationTTL = 5 * time.Minute
)

type desiredAccount struct {
	accountID string
	sandbox   bool
}

type boundAccountActivation struct {
	accountID string
	expiresAt time.Time
}

// Syncer reconciles referenced QQ bot accounts into bot-bridge and removes
// released runtime connections. It is safe for concurrent use by the
// background loop, mutation triggers, and delivery resync retries.
type Syncer struct {
	store    store.Store
	client   *Client
	logger   *slog.Logger
	interval time.Duration
	trigger  chan struct{}
	now      func() time.Time

	stateMu           sync.Mutex
	applied           map[string]string
	pendingDelete     map[string]struct{}
	pendingDeletesSet bool
	activations       map[string]boundAccountActivation
}

// NewSyncer creates a reconciler. A non-positive interval selects 30 seconds.
func NewSyncer(st store.Store, client *Client, logger *slog.Logger, interval time.Duration) *Syncer {
	if logger == nil {
		logger = slog.Default()
	}
	if interval <= 0 {
		interval = defaultSyncInterval
	}
	return &Syncer{
		store:         st,
		client:        client,
		logger:        logger,
		interval:      interval,
		trigger:       make(chan struct{}, 1),
		now:           time.Now,
		applied:       make(map[string]string),
		pendingDelete: make(map[string]struct{}),
		activations:   make(map[string]boundAccountActivation),
	}
}

// ActivateBoundAccount keeps a newly QR-bound account connected for a short
// grace period even before any qq_bot channel references it. The mobile QQ
// connect page waits for the bot to appear online; the regular sync loop
// disconnects the account after the grace period if it is still unreferenced.
func (s *Syncer) ActivateBoundAccount(accountID string) {
	accountID = strings.TrimSpace(accountID)
	if s == nil || accountID == "" {
		return
	}
	key := AccountKey(accountID, false)
	now := s.currentTime()
	s.stateMu.Lock()
	if s.activations == nil {
		s.activations = make(map[string]boundAccountActivation)
	}
	s.activations[key] = boundAccountActivation{
		accountID: accountID,
		expiresAt: now.Add(boundAccountActivationTTL),
	}
	s.stateMu.Unlock()
}

func (s *Syncer) currentTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// Trigger requests a reconcile without blocking. Multiple pending triggers are
// coalesced into one.
func (s *Syncer) Trigger() {
	if s == nil || s.trigger == nil {
		return
	}
	select {
	case s.trigger <- struct{}{}:
	default:
	}
}

// Run performs an initial reconcile, then reconciles on triggers and the
// configured interval until ctx is canceled. Sync failures are logged and do
// not terminate the loop.
func (s *Syncer) Run(ctx context.Context) {
	s.reconcileAndLog(ctx)
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.reconcileAndLog(ctx)
		case <-s.trigger:
			s.reconcileAndLog(ctx)
		}
	}
}

func (s *Syncer) reconcileAndLog(ctx context.Context) {
	if err := s.Reconcile(ctx); err != nil {
		s.logger.Warn("qq bot account sync failed", "error", sanitizeText(err.Error()))
	}
}

// Reconcile idempotently re-synchronizes all accounts referenced by qq_bot
// channels (including disabled channels) and deletes connections whose last
// reference was removed. Desired accounts are always re-PUT so a restarted
// bot-bridge can recover even when notify-hub's credentials did not change.
func (s *Syncer) Reconcile(ctx context.Context) error {
	if err := s.ensurePendingDeletesLoaded(ctx); err != nil {
		return err
	}
	channels, err := s.store.ListChannels(ctx)
	if err != nil {
		return fmt.Errorf("list channels for qq bot sync: %w", err)
	}
	desired := make(map[string]desiredAccount)
	for i := range channels {
		if channels[i].Type != model.ChannelTypeQQBot {
			continue
		}
		cfg, err := channel.ParseQQBotConfig(channels[i].Config)
		if err != nil {
			s.logger.Warn("skip qq bot channel during sync",
				"channel_id", channels[i].ID,
				"channel_name", channels[i].Name,
				"error", sanitizeText(err.Error()))
			continue
		}
		key := AccountKey(cfg.AccountID, cfg.Sandbox)
		desired[key] = desiredAccount{accountID: cfg.AccountID, sandbox: cfg.Sandbox}
	}
	now := s.currentTime()
	s.stateMu.Lock()
	for key, activation := range s.activations {
		if !now.Before(activation.expiresAt) {
			delete(s.activations, key)
			continue
		}
		if _, exists := desired[key]; !exists {
			desired[key] = desiredAccount{accountID: activation.accountID, sandbox: false}
		}
	}
	s.stateMu.Unlock()

	var errs []error
	for _, key := range sortedDesiredKeys(desired) {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		target := desired[key]
		account, err := s.store.GetQQBotAccount(ctx, target.accountID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				s.stateMu.Lock()
				delete(s.activations, key)
				s.stateMu.Unlock()
			}
			message := sanitizeText(err.Error())
			s.logger.Warn("skip qq bot account during sync",
				"account_id", target.accountID,
				"sandbox", target.sandbox,
				"error", message)
			errs = append(errs, fmt.Errorf("load qq bot account %q: %s", target.accountID, message))
			continue
		}
		if err := s.putAccount(ctx, key, target.sandbox, account); err != nil {
			message := sanitizeText(err.Error(), account.ClientSecret)
			s.logger.Warn("sync qq bot account failed",
				"account_id", target.accountID,
				"sandbox", target.sandbox,
				"error", message)
			errs = append(errs, fmt.Errorf("sync qq bot account %q: %s", target.accountID, message))
			continue
		}
		s.stateMu.Lock()
		s.applied[key] = accountFingerprint(account.AppID, account.ClientSecret)
		_, hadPending := s.pendingDelete[key]
		if hadPending {
			delete(s.pendingDelete, key)
		}
		var persistErr error
		if hadPending {
			persistErr = s.persistPendingDeletesLocked(ctx)
		}
		s.stateMu.Unlock()
		if persistErr != nil {
			errs = append(errs, persistErr)
		}
	}

	s.stateMu.Lock()
	for key := range s.pendingDelete {
		if _, stillDesired := desired[key]; stillDesired {
			delete(s.pendingDelete, key)
		}
	}
	for key := range s.applied {
		if _, stillDesired := desired[key]; !stillDesired {
			s.pendingDelete[key] = struct{}{}
		}
	}
	deleteKeys := sortedStringSet(s.pendingDelete)
	persistErr := s.persistPendingDeletesLocked(ctx)
	s.stateMu.Unlock()
	if persistErr != nil {
		errs = append(errs, persistErr)
		return errors.Join(errs...)
	}

	for _, key := range deleteKeys {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		callCtx, cancel := context.WithTimeout(ctx, bridgeCallTimeout)
		err := s.client.DeleteAccount(callCtx, key)
		cancel()
		if err != nil {
			message := sanitizeText(err.Error())
			s.logger.Warn("delete qq bot account from bridge failed", "account_key", key, "error", message)
			errs = append(errs, fmt.Errorf("delete qq bot account %q: %s", key, message))
			continue
		}
		s.stateMu.Lock()
		delete(s.applied, key)
		delete(s.pendingDelete, key)
		persistErr := s.persistPendingDeletesLocked(ctx)
		s.stateMu.Unlock()
		if persistErr != nil {
			errs = append(errs, persistErr)
		}
	}
	return errors.Join(errs...)
}

func (s *Syncer) ensurePendingDeletesLoaded(ctx context.Context) error {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.pendingDeletesSet {
		return nil
	}
	keys, err := s.store.ListQQBotPendingDeleteKeys(ctx)
	if err != nil {
		return fmt.Errorf("load pending qq bot deletes: %w", err)
	}
	for _, key := range keys {
		if key != "" {
			s.pendingDelete[key] = struct{}{}
		}
	}
	s.pendingDeletesSet = true
	return nil
}

func (s *Syncer) persistPendingDeletesLocked(ctx context.Context) error {
	if err := s.store.ReplaceQQBotPendingDeleteKeys(ctx, sortedStringSet(s.pendingDelete)); err != nil {
		return fmt.Errorf("persist pending qq bot deletes: %w", err)
	}
	return nil
}

// SyncAccount synchronizes one account+sandbox pair. It is used by the sender
// for a single resync-and-retry when bot-bridge reports account_unavailable.
// It never waits on a global reconciliation lock and honors ctx cancellation.
func (s *Syncer) SyncAccount(ctx context.Context, accountID string, sandbox bool) error {
	if err := s.ensurePendingDeletesLoaded(ctx); err != nil {
		return err
	}
	account, err := s.store.GetQQBotAccount(ctx, accountID)
	if err != nil {
		return fmt.Errorf("load qq bot account %q: %s", accountID, sanitizeText(err.Error()))
	}
	key := AccountKey(accountID, sandbox)
	if err := s.putAccount(ctx, key, sandbox, account); err != nil {
		return fmt.Errorf("sync qq bot account %q: %s", accountID, sanitizeText(err.Error(), account.ClientSecret))
	}
	s.stateMu.Lock()
	s.applied[key] = accountFingerprint(account.AppID, account.ClientSecret)
	_, hadPending := s.pendingDelete[key]
	if hadPending {
		delete(s.pendingDelete, key)
	}
	var persistErr error
	if hadPending {
		persistErr = s.persistPendingDeletesLocked(ctx)
	}
	s.stateMu.Unlock()
	if persistErr != nil {
		return persistErr
	}
	return nil
}

func (s *Syncer) putAccount(ctx context.Context, key string, sandbox bool, account *model.QQBotAccount) error {
	callCtx, cancel := context.WithTimeout(ctx, bridgeCallTimeout)
	defer cancel()
	return s.client.PutAccount(callCtx, key, AccountCredentials{
		AppID:        account.AppID,
		ClientSecret: account.ClientSecret,
		Sandbox:      sandbox,
	})
}

func accountFingerprint(appID, secret string) string {
	sum := sha256.Sum256([]byte(appID + "\x00" + secret))
	return hex.EncodeToString(sum[:])
}

func sortedDesiredKeys(desired map[string]desiredAccount) []string {
	keys := make([]string, 0, len(desired))
	for key := range desired {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func sortedStringSet(set map[string]struct{}) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
