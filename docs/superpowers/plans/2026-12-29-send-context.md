# Send-Key Context Endpoint Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace `GET /api/v1/send/channels` with send-key-only `GET /api/v1/send/context` returning key, application, route, and channel metadata.

**Architecture:** Store the authenticated send key in Gin context during auth middleware, add a service method resolving key context even for disabled/unbound routes, expose a new handler, and remove the legacy handler/route. Update HTTP/service/E2E tests and docs.

**Tech Stack:** Go, Gin, SQLite, Python E2E, embedded static UI unchanged.

**Spec:** `docs/superpowers/specs/2026-12-29-send-context-design.md`

## Global Constraints

- Endpoint path exactly `GET /api/v1/send/context`.
- Send-key only; admin key/session returns `403 forbidden`.
- Valid key returns `200` for disabled/unbound/unavailable route; `channels` must be `[]` in that case.
- Keep `POST /api/v1/notifications` and its route error behavior unchanged.
- Do not keep `/api/v1/send/channels`; it must return `404`.
- No database migration, no version change; docs use placeholder domains/keys only.

## Review Focus

- Unbound legacy key returns `route_id=""`, `route_name=""`, `route_enabled=false`, `channels=[]`.
- Disabled route returns route id/name with `route_enabled=false`, `channels=[]`.
- Missing/foreign stored route does not leak foreign route name and returns `route_enabled=false`.
- Deleted/expired key and disabled application still return `401`.
- Admin key/session on `/send/context` returns `403`, and old `/send/channels` returns `404`.

---

### Task 1: Auth Context and Service

**Files:** `internal/httpapi/middleware.go`, `internal/service/send_keys.go`, `internal/service/send_keys_test.go`

- [ ] Add `authSendKeyKey` context storage and helper `authSendKeyFrom(c) *model.SendKey`; store validated key in auth middleware.
- [ ] Add service `SendKeyContext` struct and `GetSendKeyContext(ctx, key) (*SendKeyContext, error)` implementing route resolution/disabled/unbound behavior and channel filtering.
- [ ] Add service tests for active route channels, disabled route, unbound key, missing/foreign route.
- [ ] Run `go test ./internal/service ./internal/httpapi` and commit.

### Task 2: Replace HTTP Endpoint

**Files:** `internal/httpapi/router.go`, `internal/httpapi/notification_handlers.go`, `internal/httpapi/*_test.go`

- [ ] Register `GET /send/context` with `adminOrSend`, `rateLimit`, new handler; handler rejects admin scope with `403` and emits context view.
- [ ] Remove `/send/channels` route, old handler/views, and unused service helper if no longer used.
- [ ] Update all HTTP tests to use `/send/context`; add explicit 200 context assertions for unbound/disabled route, 403 admin, 404 old endpoint, and key metadata/channels shape.
- [ ] Run `go test ./...` and commit.

### Task 3: E2E and Documentation

**Files:** `scripts/e2e_test.py`, `README.md`, `AGENTS.md`, `docs/api.md`, `docs/design.md`, `docs/integration.md`, `docs/operations.md`

- [ ] Update E2E assertions to `/send/context` and new semantics (valid key 200 with route flags/channels; admin 403; old endpoint 404).
- [ ] Update docs/examples for new endpoint, response, removed old endpoint, and downstream behavior.
- [ ] Run `make check`, `make test-race`, `make release-check`, `python3 scripts/e2e_test.py --build`; verify old path 404 and docs placeholders.
- [ ] Commit docs/E2E, push branch via `with-coding-bot`, open PR.
