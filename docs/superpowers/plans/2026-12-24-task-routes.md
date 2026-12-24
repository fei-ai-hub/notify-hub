# Task Routes Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add application-owned task routes with per-channel minimum severity, route-bound send keys that submit without `channels`, and `skipped` delivery/notification semantics end to end.

**Architecture:** A new SQLite migration adds `send_routes`, `send_route_channels`, and route/skip fields. The store gains route CRUD, route-scoped idempotency lookup, and skipped delivery persistence. A new service module validates routes and resolves route sends into real or skipped deliveries before dispatching only real targets. HTTP handlers expose admin route APIs and a route-bound send-key submission path; the embedded Web UI manages routes and displays route/skipped information.

**Tech Stack:** Go 1.27, Gin, modernc SQLite, Prometheus client, embedded vanilla JS/CSS UI, Playwright browser E2E, Markdown docs.

**Spec:** `docs/superpowers/specs/2026-12-24-task-routes-design.md`

## Global Constraints

- Do not change version declarations, release tags, GitHub Releases, or production deployments.
- Do not allow send keys to submit `channels`; reject the field even when empty or null.
- Require `severity` on every notification submission; route minimum severity defaults to `info` only on route creation.
- Admin/session manual sends keep explicit non-empty `channels` and empty route/application attribution.
- Skipped deliveries have no attempts, an empty error, `skip_reason`, and `finished_at` equal to delivery/notification creation time; skipped deliveries do not increment `notify_hub_deliveries_total` or `notify_hub_deliveries_in_flight`.
- Notification idempotency scope is route-scoped for route sends, application-scoped for legacy notifications, and empty-scoped for admin/session sends; route fingerprint includes title/content/severity/metadata only.
- Channel deletion returns `409 channel_in_use` while bound to any route, before checking `notification_processing`.
- All mutation audit logs must omit channel configs, secrets, hashes, and plaintext keys.

## Review Focus

- `channels` present as `[]`, `null`, or non-array on send-key submission must still return `400 invalid_request` before persistence.
- A replay of an idempotent route notification must succeed even after the route is disabled, while a new key on that route returns `403 route_disabled`.
- A channel both route-bound and referenced by a processing notification must return `channel_in_use` on delete until unbound.
- An old send key with empty `route_id` must fail with `403 route_not_configured` even if legacy `allowed_channels` was empty.
- All-skipped notifications must persist as `201` with status `skipped`, skipped delivery rows with no attempts, and only `deliveries_skipped_total` + `notifications_total{status="skipped"}` increments.

---

### Task 1: Migration, Models, and Store Foundation

**Files:**
- Create: `internal/store/migrations/015_send_routes.sql`
- Modify: `internal/model/model.go`
- Modify: `internal/store/store.go`
- Modify: `internal/store/sqlite.go`
- Modify: `internal/store/send_keys.go`
- Create: `internal/store/routes.go`
- Test: `internal/store/migration_test.go`, `internal/store/sqlite_test.go`, `internal/store/send_keys_test.go`, new `internal/store/routes_test.go`

**Interfaces:**
- Model additions: `SendRoute`, `RouteChannel`, `IdempotencyScope{Value() string}`, `Delivery.SkipReason`, `Notification.RouteID/RouteName`, `NotificationFilter.RouteID`, enums `StatusSkipped`, `DeliveryStatusSkipped`, skip reason constants `SkipReasonSeverityBelowMinimum`, `SkipReasonChannelDisabled`, `SkipReasonChannelUnavailable`, and `Severity.Meets(min)`.
- Store additions: route methods `CreateRoute(ctx, *model.SendRoute) error`, `GetRoute(ctx, string) (*model.SendRoute, error)`, `ListRoutes(ctx, applicationID string) ([]model.SendRoute, error)`, `UpdateRoute(ctx, *model.SendRoute, replaceChannels bool) error`, `RouteChannelInUse(ctx, channelID string) (bool, error)`; send-key `UpdateSendKeyRoute(ctx, id, routeID string) error`; idempotency `GetNotificationByIdempotencyKey(ctx, model.IdempotencyScope, key string)`.
- Migration 015 creates route/binding tables, nullable `send_keys.route_id` and `notifications.route_id`, `deliveries.skip_reason`, and expression unique idempotency index using `route:<id>`, `application:<id>`, or empty scope.

- [ ] Add migration and model/store implementation; update SQL selects/inserts/loads for route joins, `route_id`, `skip_reason`, skipped finished times, route filters, and skipped-aware recovery status derivation.
- [ ] Add migration 015 test preserving pre-upgrade notifications in application scope and proving route/admin/legacy scopes coexist; add store route CRUD/binding/channel-in-use tests, route-scoped idempotency tests, skipped delivery round-trip tests, and update send-key store tests for route fields.
- [ ] Run `go test ./internal/store ./internal/model` (compile call sites as needed) and commit.

### Task 2: Route CRUD, Send-Key Route Binding, and Channel Deletion Guard

**Files:**
- Create: `internal/service/routes.go`
- Modify: `internal/service/service.go`, `internal/service/send_keys.go`, `internal/service/channels.go`, `internal/service/applications.go`
- Test: `internal/service/routes_test.go`, `internal/service/send_keys_test.go`, `internal/service/applications_test.go`, `internal/service/delete_test.go`

**Interfaces:**
- Errors: `ErrRouteNotFound`, `ErrRouteNotConfigured`, `ErrRouteUnavailable`, `ErrRouteDisabled`, `ErrRouteChannelInUse`.
- Route service: `RouteChannelInput{ChannelID, MinSeverity}`, `RouteInput{ApplicationID, Name, Enabled, Channels}`, `RoutePatch{Name, Enabled, Channels *[]RouteChannelInput}`, `ListRoutes(ctx, applicationID)`, `GetRoute(ctx, id)`, `CreateRoute(ctx, RouteInput)`, `UpdateRoute(ctx, id, RoutePatch)`.
- Send-key service: `SendKeyInput.ApplicationID/RouteID/Name/ExpiresAt` (no allowed channels), `PatchSendKey(ctx, id, routeID)`, `ResolveSendRoute(ctx, applicationID, routeID)`, `ListRouteChannels(ctx, applicationID, routeID)`, `ListEnabledChannels(ctx)`.
- `DeleteChannel` checks `RouteChannelInUse` under `retryMu` before active-notification check and returns `ErrRouteChannelInUse`.

- [ ] Implement route validation (trim names 1–100 runes, app existence, channels 1–100 unique existing, create default enabled true/min `info`, patch requires valid explicit min severity), route uniqueness/conflicts, send-key create/patch route ownership, disabled-route allowance on binding, and channel deletion precedence.
- [ ] Update `CreateSendKey` callers/tests to create routes; add validation, cross-application rejection, patch, conflict, deletion precedence tests; run service tests and commit.

### Task 3: Route Send Path, Skipped Deliveries, Idempotency, and Metrics

**Files:**
- Modify: `internal/service/service.go`
- Modify: `internal/service/retry.go`
- Modify: `internal/metrics/metrics.go`
- Test: `internal/service/service_test.go`, `internal/service/retry_test.go`, new `internal/service/route_send_test.go`

**Interfaces:**
- `RouteSendInput{Title, Content, Severity, Metadata, RouteID, ApplicationID, IdempotencyKey}`; `SendViaRoute(ctx, RouteSendInput) (*model.Notification, error)`.
- `SendInput` retains explicit `Channels` for admin/session manual sends, requires severity, and has no allowlist semantics.
- `metrics.DeliveriesSkippedTotal` counter vec labels `type,reason`.
- Dispatch refactored to accept only real `(channel, *delivery)` targets; route delivery construction classifies missing/unreadable -> unavailable, disabled -> disabled, below minimum -> severity, else resolves config and dispatches.

- [ ] Implement route send preflight/body validation/idempotent replay-before-disabled check/persist/classify/skip metrics/dispatch; all-skipped persists `skipped` with `finished_at` and increments notification metric; mixed derives status from real deliveries only. Update retry status derivation to ignore skipped deliveries.
- [ ] Replace/update old allowlist tests with route send tests covering severity threshold, disabled/missing channels, all-skipped response and metrics, mixed outcomes, route idempotency isolation, rotation replay, disabled-route replay/new denial, unbound old key, and admin manual path severity requirement.
- [ ] Run `go test ./internal/service ./internal/metrics` and commit.

### Task 4: HTTP API for Routes, Send Keys, Notification Submission, and Export

**Files:**
- Create: `internal/httpapi/route_handlers.go`
- Modify: `internal/httpapi/router.go`, `internal/httpapi/middleware.go`, `internal/httpapi/handlers.go`, `internal/httpapi/send_key_handlers.go`, `internal/httpapi/notification_handlers.go`
- Test: `internal/httpapi/api_test.go`, `internal/httpapi/audit_test.go`

**Interfaces:**
- Admin routes: `GET/POST /api/v1/routes`, `GET/PATCH /api/v1/routes/:id`; no delete route.
- `PATCH /api/v1/send-keys/:id` accepts only `{route_id}`.
- Send-key `POST /notifications` branch validates route configured before strict body decode, rejects `channels` presence, passes route identity; admin branch requires non-empty `channels` and `severity`.
- `GET /send/channels` returns route-bound enabled channels with `min_severity` for send keys (403 route errors) and all enabled channels without `min_severity` for admin/session.
- Parse `route_id` filter, include route/skipped fields in JSON, CSV header `id,application_id,application_name,route_id,route_name,title,content,severity,status,created_at,finished_at,delivery_count,success_count,failed_count,pending_count,skipped_count,channels`, accept `skipped` status/delivery filters.
- Error mapping for route errors and `channel_in_use`; audit route/send-key changes without secrets/configs.

- [ ] Implement handlers/middleware/routing/error mappings and strict JSON validation.
- [ ] Update existing HTTP tests and add route API, send-key patch/route fields, send-key submission rejection/status/error codes, send/channels dual path, export CSV/skipped filter/route filter, channel delete precedence, and audit tests.
- [ ] Run `go test ./internal/httpapi` and commit.

### Task 5: Web Console Routes, Key Binding, and Skipped Display

**Files:**
- Modify: `web/app.js`, `web/styles.css`
- Test: `scripts/ui_test.mjs`

**Interfaces:**
- Application panel loads `/routes` with applications/keys, shows each app’s routes with binding summaries and create/edit controls; route modal manages name/enabled/channel bindings with min severity, disabled channel markers, add/remove/duplicate validation.
- Send-key create/rotate modal selects a route (required, prefill rotation route); key rows show route name or unbound warning plus “调整路由” modal issuing `PATCH /send-keys/:id`; no channel allowlist UI.
- Notifications load routes for `route_id` filter; display application/route names; badge/filter skipped deliveries and show skip reasons; manual send keeps explicit channels with required severity default `info`.

- [ ] Implement UI state, rendering, event handlers, API calls, and styles.
- [ ] Rewrite browser E2E flow to cover route create/edit, route-bound key create/rotate/edit route, route send with skipped delivery and reason, route filter/skipped filter/detail, manual send severity, retry/delete. Run Go full check plus browser E2E when environment supports it.
- [ ] Commit UI and E2E changes.

### Task 6: Documentation and Final Verification

**Files:**
- Modify: `README.md`, `AGENTS.md`, `web/README.md`, `docs/api.md`, `docs/design.md`, `docs/integration.md`, `docs/operations.md`

- [ ] Update all docs for task routes, send-key route binding, no `channels` on send keys, required `severity`, skipped statuses/reasons/metrics, route idempotency scope, routes/send-key APIs, UI behavior, and upgrade safety (backup before upgrade, do not auto-convert legacy empty `allowed_channels` to broadcast, bind legacy keys via PATCH).
- [ ] Run `make check`, `make test-race`, `make scripts-test`, and relevant browser E2E/build checks; fix failures.
- [ ] Review `git diff`, commit, push `feat/task-routes`, create PR authored by `wangdali-agent-bot` targeting `main`; do not approve/merge/release/deploy.
