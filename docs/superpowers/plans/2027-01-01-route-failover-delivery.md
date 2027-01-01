# Route Failover Delivery Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add an ordered first-success (`failover`) delivery mode to task routes while preserving existing broadcast delivery.

**Architecture:** Store route delivery mode and channel order in SQLite; snapshot mode and delivery order on notifications/deliveries; dispatch failover routes serially until first success, recording later channels as skipped; protect manual retry from duplicate delivery after success; expose mode/order in API, UI and docs.

**Tech Stack:** Go, SQLite migrations, Gin HTTP API, vanilla JS Web UI, Playwright E2E.

**Spec:** `docs/superpowers/specs/2027-01-01-route-failover-delivery-design.md`

## Global Constraints

- Existing `broadcast` routes keep default behavior and channel ordering.
- Never expose channel secrets/config in route/notification/error responses.
- All migrations must preserve existing data and idempotency keys.
- Every behavior change is driven by a failing test first (`make check`, `make test-race`, browser E2E before completion).

## Review Focus

- Legacy rows after migration must default to `broadcast` with predictable channel/delivery ordering.
- Failover must not send after the first success; later deliveries must be `skipped` without outbound calls.
- Retry of a failover notification that already succeeded must not duplicate primary delivery.
- Global timeout expiry must leave no `pending` deliveries.
- Concurrent/partial channel errors must still produce a terminal notification status.

---

### Task 1: Schema, models, and store support

**Files:**
- Create: `internal/store/migrations/017_route_delivery_mode.sql`
- Modify: `internal/model/model.go`, `internal/store/store.go`, `internal/store/routes.go`, `internal/store/sqlite.go`
- Test: `internal/store/migration_test.go`, `internal/store/routes_test.go`

**Interfaces:**
- `model.DeliveryMode` with `DeliveryModeBroadcast = "broadcast"`, `DeliveryModeFailover = "failover"`, `Valid()`.
- `model.SendRoute.DeliveryMode DeliveryMode`, `model.RouteChannel.Position int`.
- `model.Notification.DeliveryMode DeliveryMode`, `model.Delivery.Position int`.
- `model.SkipReasonPreviousChannelSucceeded = "previous_channel_succeeded"`, `model.SkipReasonDispatchTimeout = "dispatch_timeout"`.
- `store.Store.MarkDeliverySkipped(ctx, deliveryID, reason string, finishedAt time.Time) error`.
- Store route queries write/read mode and position, order failover channels by position and broadcast channels by name.
- Store notification/delivery queries write/read mode and positions, order deliveries by position then legacy channel name.

- [ ] **Step 1: Write failing store/migration tests**
  - Migration test opens a DB created before `017_route_delivery_mode.sql` with legacy route, binding, notification and delivery; asserts defaults `broadcast`/position 0 and new failover route round-trip/order.
  - Store test creates failover route channels out of alphabetical order and asserts `GetRoute`/`ListRoutes` preserve position order.
  - Store test creates notification deliveries with positions and asserts `GetNotification` returns ordered deliveries and `MarkDeliverySkipped` updates pending delivery.
- [ ] **Step 2: Run failing tests** (`go test ./internal/store -run 'Migration017|Route|Notification'`).
- [ ] **Step 3: Implement migration, model fields, store SQL/scan/sort and MarkDeliverySkipped.**
- [ ] **Step 4: Run store tests green and `go test ./internal/store`.**

### Task 2: Route service, API and send context

**Files:**
- Modify: `internal/service/routes.go`, `internal/service/send_keys.go`, `internal/httpapi/route_handlers.go`, `internal/httpapi/notification_handlers.go`
- Test: `internal/service/routes_test.go`, `internal/httpapi/routes_test.go`, `internal/httpapi/api_test.go`

**Interfaces:**
- `service.RouteInput.DeliveryMode model.DeliveryMode`; `service.RoutePatch.DeliveryMode *model.DeliveryMode`.
- `normalizeRouteChannels` assigns `Position: i+1`; `normalizeDeliveryMode` validates/defaults.
- `service.SendKeyContext.DeliveryMode model.DeliveryMode` and HTTP `delivery_mode` field.
- Route POST/PATCH accept `delivery_mode`; invalid values return `400 invalid_request`; PATCH with only mode works.
- Failover route responses preserve binding order; broadcast responses remain name-sorted.

- [ ] **Step 1: Write failing service/HTTP tests** for default mode, failover create/update, invalid mode, channel order, PATCH mode-only, send context mode/order, audit mode.
- [ ] **Step 2: Run failing tests.**
- [ ] **Step 3: Implement service normalization/order, API handlers, audit fields and send context mode/order.**
- [ ] **Step 4: Run `go test ./internal/service ./internal/httpapi` green.**

### Task 3: Failover dispatch engine

**Files:**
- Modify: `internal/service/route_send.go`, `internal/service/retry.go`, `internal/service/service.go`
- Test: `internal/service/route_send_test.go`, `internal/service/retry_test.go`

**Interfaces:**
- `SendViaRoute` snapshots `Notification.DeliveryMode` and per-delivery `Position`.
- `dispatchFailover(ctx, notification, channels, deliveries)` serially attempts eligible channels; records skipped reasons for post-success and timeout; updates metrics and terminal status.
- `deriveNotificationStatus(deliveries, mode)` treats any success as `success` in failover.
- Failover retry: when any success exists return `ErrNoFailedDeliveries`; otherwise retry failed deliveries in position order, stop on first success.

- [ ] **Step 1: Write failing service tests** covering first success stops later channels (no outbound call, skipped reason), first failure falls through to success with overall success, skipped disabled/severity/unavailable continues, all fail/skip, timeout no pending deliveries, idempotent replay no resend, retry duplicate protection and ordered retry.
- [ ] **Step 2: Run failing tests.**
- [ ] **Step 3: Implement failover dispatch/status/metrics and failover retry behavior.**
- [ ] **Step 4: Run `go test ./internal/service -run 'Route|Retry'` and full service tests.**

### Task 4: Web UI route mode, ordering and notification handling

**Files:**
- Modify: `web/app.js`, `web/styles.css` (only if needed)
- Test: `scripts/ui_test.mjs`

**Interfaces:**
- Route editor `#route-delivery-mode` (`broadcast`/`failover`); failover rows render position and `move-route-binding-up/down` actions.
- Route submit sends `delivery_mode` and ordered channels; route summary shows `顺序：A → B` for failover.
- Skip labels add `previous_channel_succeeded`/`dispatch_timeout`; notification detail hides retry when failover already has success; delivery shows position.
- E2E creates/edits a failover route with reordered bindings and verifies response order plus UI summary.

- [ ] **Step 1: Extend Playwright E2E with failing assertions for failover route creation/order and UI labels.**
- [ ] **Step 2: Run browser E2E to confirm failure.**
- [ ] **Step 3: Implement UI changes in `web/app.js` (and styles if needed).**
- [ ] **Step 4: Run browser E2E green.**

### Task 5: Documentation and full verification

**Files:**
- Modify: `docs/api.md`, `docs/design.md`, `docs/operations.md`, `AGENTS.md`, `README.md`

- [ ] **Step 1: Document `delivery_mode`/ordering/failover semantics/status/retry/skip reasons/migration 017.**
- [ ] **Step 2: Run `make check`, `make test-race`, `make scripts-test`, `make release-check`.**
- [ ] **Step 3: Run Docker E2E `python3 scripts/e2e_test.py --build` and browser E2E.**
- [ ] **Step 4: Review diff, run fresh review, fix findings, commit.**
