package qqbot

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultBindSessionTTL       = 5 * time.Minute
	maxBindSessionsPerPrincipal = 3
)

var (
	// ErrBindSessionExpired marks missing, canceled, consumed or expired bind sessions.
	ErrBindSessionExpired = errors.New("qq bot bind session expired")
	// ErrBindSessionNotReady marks a bind session that has not produced credentials yet.
	ErrBindSessionNotReady = errors.New("qq bot bind session not ready")
	// ErrBindSessionInvalid marks malformed bind session requests.
	ErrBindSessionInvalid = errors.New("invalid qq bot bind session request")
)

// BindSessionCreated is returned when a new QR binding session is created.
type BindSessionCreated struct {
	ID        string
	QRURL     string
	ExpiresAt time.Time
}

// BindSessionPollResult is the browser-safe binding status. It never carries a
// client secret.
type BindSessionPollResult struct {
	Status     string
	AppID      string
	Error      string
	QRRevision string
}

// BindSessionCredentials are the one-time credentials held in notify-hub
// memory until an account create/update consumes the session.
type BindSessionCredentials struct {
	AppID        string
	ClientSecret string
}

type localBindSession struct {
	id           string
	principal    string
	qrURL        string
	qrRevision   uint64
	status       string
	appID        string
	clientSecret string
	errMsg       string
	createdAt    time.Time
	expiresAt    time.Time
	polling      bool
	pollDone     chan struct{}
}

func (s *localBindSession) scrub() {
	s.qrURL = ""
	s.appID = ""
	s.clientSecret = ""
	s.errMsg = ""
}

// BindSessionManager coordinates in-memory QR binding sessions with bot-bridge.
type BindSessionManager struct {
	client *Client
	ttl    time.Duration
	now    func() time.Time

	createMu sync.Mutex
	mu       sync.Mutex
	sessions map[string]*localBindSession
}

// NewBindSessionManager creates a manager with a five-minute default TTL.
func NewBindSessionManager(client *Client, ttl time.Duration) *BindSessionManager {
	if ttl <= 0 {
		ttl = defaultBindSessionTTL
	}
	return &BindSessionManager{
		client:   client,
		ttl:      ttl,
		now:      time.Now,
		sessions: make(map[string]*localBindSession),
	}
}

// Create starts a new QR binding session for one administrator principal.
// When a principal has too many pending sessions, the oldest is canceled.
func (m *BindSessionManager) Create(ctx context.Context, principal string) (BindSessionCreated, error) {
	principal = strings.TrimSpace(principal)
	if principal == "" {
		return BindSessionCreated{}, fmt.Errorf("%w: principal is required", ErrBindSessionInvalid)
	}
	if m.client == nil {
		return BindSessionCreated{}, fmt.Errorf("qq bot bridge client is not configured")
	}
	m.createMu.Lock()
	defer m.createMu.Unlock()
	if err := ctx.Err(); err != nil {
		return BindSessionCreated{}, err
	}

	now := m.now()
	var evicted []string
	m.mu.Lock()
	m.sweepLocked(now)
	var owned []*localBindSession
	for _, session := range m.sessions {
		if session.principal == principal {
			owned = append(owned, session)
		}
	}
	if len(owned) >= maxBindSessionsPerPrincipal {
		sort.Slice(owned, func(i, j int) bool {
			if owned[i].createdAt.Equal(owned[j].createdAt) {
				return owned[i].id < owned[j].id
			}
			return owned[i].createdAt.Before(owned[j].createdAt)
		})
		oldest := owned[0]
		delete(m.sessions, oldest.id)
		oldest.scrub()
		evicted = append(evicted, oldest.id)
	}
	m.mu.Unlock()

	for _, id := range evicted {
		callCtx, cancel := context.WithTimeout(ctx, bridgeCallTimeout)
		_ = m.client.DeleteBindSession(callCtx, id)
		cancel()
	}

	callCtx, cancel := context.WithTimeout(ctx, bridgeCallTimeout)
	created, err := m.client.CreateBindSession(callCtx)
	cancel()
	if err != nil {
		return BindSessionCreated{}, err
	}
	created.ID = strings.TrimSpace(created.ID)
	created.QRURL = strings.TrimSpace(created.QRURL)
	if created.ID == "" || created.QRURL == "" {
		return BindSessionCreated{}, errors.New("qq bot bridge returned an incomplete bind session")
	}
	expiresAt := created.ExpiresAt
	if maxExpiry := now.Add(m.ttl); expiresAt.IsZero() || expiresAt.After(maxExpiry) {
		expiresAt = maxExpiry
	}
	if !expiresAt.After(now) {
		return BindSessionCreated{}, fmt.Errorf("qq bot bridge returned an expired bind session")
	}

	m.mu.Lock()
	if _, exists := m.sessions[created.ID]; exists {
		m.mu.Unlock()
		return BindSessionCreated{}, errors.New("qq bot bridge returned a duplicate bind session")
	}
	m.sessions[created.ID] = &localBindSession{
		id:         created.ID,
		principal:  principal,
		qrURL:      created.QRURL,
		qrRevision: 1,
		status:     "pending",
		createdAt:  now,
		expiresAt:  expiresAt,
	}
	m.mu.Unlock()
	created.ExpiresAt = expiresAt
	return BindSessionCreated{ID: created.ID, QRURL: created.QRURL, ExpiresAt: expiresAt}, nil
}

// Poll refreshes a pending session from bot-bridge and caches one-time
// credentials in memory when the scan succeeds. The manager lock is released
// during bridge I/O so one slow account cannot block other principals.
func (m *BindSessionManager) Poll(ctx context.Context, principal, id string) (BindSessionPollResult, error) {
	principal = strings.TrimSpace(principal)
	m.mu.Lock()
	session, err := m.sessionLocked(principal, id)
	if err != nil {
		m.mu.Unlock()
		return BindSessionPollResult{}, err
	}
	if session.status != "pending" {
		result := pollResult(session)
		m.mu.Unlock()
		return result, nil
	}
	if session.polling {
		done := session.pollDone
		m.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return BindSessionPollResult{}, ctx.Err()
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		current := m.sessions[id]
		if current != session || current.principal != principal {
			return BindSessionPollResult{}, ErrBindSessionExpired
		}
		if !m.now().Before(session.expiresAt) {
			m.removeLocked(id)
			return BindSessionPollResult{}, ErrBindSessionExpired
		}
		return pollResult(session), nil
	}
	if m.client == nil {
		m.mu.Unlock()
		return BindSessionPollResult{}, fmt.Errorf("qq bot bridge client is not configured")
	}
	session.polling = true
	session.pollDone = make(chan struct{})
	m.mu.Unlock()

	callCtx, cancel := context.WithTimeout(ctx, bridgeCallTimeout)
	state, err := m.client.GetBindSession(callCtx, id)
	cancel()
	if err != nil {
		m.mu.Lock()
		defer m.mu.Unlock()
		if isBridgeErrorCode(err, ErrorCodeBindSessionExpired) {
			if m.sessions[id] == session {
				m.removeLocked(id)
			}
			finishPollLocked(session)
			return BindSessionPollResult{}, ErrBindSessionExpired
		}
		finishPollLocked(session)
		return BindSessionPollResult{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions[id] != session || session.principal != principal || !m.now().Before(session.expiresAt) {
		if m.sessions[id] == session {
			m.removeLocked(id)
		}
		finishPollLocked(session)
		return BindSessionPollResult{}, ErrBindSessionExpired
	}
	var stateErr error
	switch state.Status {
	case "pending":
		if qrURL := strings.TrimSpace(state.QRURL); qrURL != "" && qrURL != session.qrURL {
			session.qrURL = qrURL
			session.qrRevision++
		}
		if !state.ExpiresAt.IsZero() && state.ExpiresAt.Before(session.expiresAt) {
			session.expiresAt = state.ExpiresAt
		}
	case "succeeded":
		appID := strings.TrimSpace(state.AppID)
		if appID == "" || state.ClientSecret == "" {
			session.status = "failed"
			session.errMsg = "qq bot bridge returned invalid binding credentials"
		} else {
			session.status = "succeeded"
			session.appID = appID
			session.clientSecret = state.ClientSecret
		}
	case "failed":
		session.status = "failed"
		session.errMsg = sanitizeText(state.Error)
		if session.errMsg == "" {
			session.errMsg = "qq bot QR binding failed"
		}
	default:
		stateErr = fmt.Errorf("qq bot bridge returned unknown bind status %q", state.Status)
	}
	result := pollResult(session)
	finishPollLocked(session)
	return result, stateErr
}

// QRCode returns the SVG QR code for an active session.
func (m *BindSessionManager) QRCode(principal, id string) ([]byte, error) {
	m.mu.Lock()
	session, err := m.sessionLocked(principal, id)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	qrURL := session.qrURL
	m.mu.Unlock()
	if qrURL == "" {
		return nil, ErrBindSessionExpired
	}
	return GenerateQRSVG(qrURL)
}

// Consume returns one-time credentials and destroys the session.
func (m *BindSessionManager) Consume(principal, id string) (BindSessionCredentials, error) {
	m.mu.Lock()
	session, err := m.sessionLocked(principal, id)
	if err != nil {
		m.mu.Unlock()
		return BindSessionCredentials{}, err
	}
	if session.status != "succeeded" {
		m.mu.Unlock()
		return BindSessionCredentials{}, ErrBindSessionNotReady
	}
	credentials := BindSessionCredentials{AppID: session.appID, ClientSecret: session.clientSecret}
	m.removeLocked(id)
	m.mu.Unlock()

	if m.client != nil {
		callCtx, cancel := context.WithTimeout(context.Background(), bridgeCallTimeout)
		_ = m.client.DeleteBindSession(callCtx, id)
		cancel()
	}
	return credentials, nil
}

// Cancel removes a session and asks bot-bridge to stop its connector.
func (m *BindSessionManager) Cancel(ctx context.Context, principal, id string) error {
	m.mu.Lock()
	_, err := m.sessionLocked(principal, id)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	m.removeLocked(id)
	m.mu.Unlock()
	if m.client == nil {
		return nil
	}
	callCtx, cancel := context.WithTimeout(ctx, bridgeCallTimeout)
	defer cancel()
	return m.client.DeleteBindSession(callCtx, id)
}

func (m *BindSessionManager) sessionLocked(principal, id string) (*localBindSession, error) {
	principal = strings.TrimSpace(principal)
	m.sweepLocked(m.now())
	session := m.sessions[id]
	if session == nil || session.principal != principal {
		return nil, ErrBindSessionExpired
	}
	return session, nil
}

func (m *BindSessionManager) sweepLocked(now time.Time) {
	for id, session := range m.sessions {
		if !now.Before(session.expiresAt) {
			session.scrub()
			delete(m.sessions, id)
		}
	}
}

func (m *BindSessionManager) removeLocked(id string) {
	if session := m.sessions[id]; session != nil {
		session.scrub()
		delete(m.sessions, id)
	}
}

func finishPollLocked(session *localBindSession) {
	if !session.polling {
		return
	}
	session.polling = false
	if session.pollDone != nil {
		close(session.pollDone)
		session.pollDone = nil
	}
}

func pollResult(session *localBindSession) BindSessionPollResult {
	switch session.status {
	case "succeeded":
		return BindSessionPollResult{Status: "succeeded", AppID: session.appID}
	case "failed":
		return BindSessionPollResult{Status: "failed", Error: session.errMsg}
	default:
		return BindSessionPollResult{
			Status:     "pending",
			QRRevision: strconv.FormatUint(session.qrRevision, 10),
		}
	}
}

func isBridgeErrorCode(err error, code string) bool {
	var bridgeErr *BridgeError
	return errors.As(err, &bridgeErr) && bridgeErr.Code == code
}
