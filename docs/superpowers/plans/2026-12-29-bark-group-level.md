# Bark Group and Level Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add configurable `group` (default `notify-hub`) and `level` (default `active`) fields to the Bark channel and send them in Bark `/push` payloads.

**Architecture:** Extend the Bark channel JSON config/validation/payload in `internal/channel/bark.go` using defaults at parse time, then expose the optional fields in the Web console and cover them with unit, HTTP, browser, and Docker E2E tests. No database migration or send API changes.

**Tech Stack:** Go 1.27, Gin, SQLite, embedded vanilla JS/CSS Web console, Python Docker E2E, Playwright browser E2E.

**Spec:** `docs/superpowers/specs/2026-12-29-bark-group-level-design.md`

## Global Constraints

- `group`: optional, trim; blank/omitted -> `notify-hub`; max 256 Unicode chars; no control chars.
- `level`: optional, trim; blank/omitted -> `active`; allowed values only `active`, `passive`, `timeSensitive`, `critical`.
- Outbound Bark `/push` JSON always includes exactly `device_key`, `title`, `body`, `group`, `level`; never severity/metadata/ID/footer.
- `device_key` remains write-only (`***` in responses/snapshots) and PATCH omitted/`***` preserves old key; non-secret fields replace as whole config (omitted group/level resolve defaults).
- Existing Bark channels without group/level keep working with defaults; no database migration; no version change; no downstream send API changes.
- Docs/examples use only `https://bark.example.com` / `example-device-key` placeholders.

## Review Focus

- Existing Bark config JSON without `group`/`level` sends defaults `group=notify-hub`, `level=active`.
- Blank/whitespace `group` or `level` resolves to default rather than sending empty values; invalid `level` (including case variants) returns validation error.
- Control characters or >256-rune group values are rejected; `critical` is accepted.
- PATCH preserving `device_key` while changing group/level updates outbound payload correctly.
- Web edit pre-fills saved group/level and never echoes `device_key`; summary shows effective group/level without leaking key.

---

### Task 1: Bark Config, Payload, and Unit Tests

**Files:**
- Modify: `internal/channel/bark.go`
- Modify: `internal/channel/bark_test.go`
- Modify: `internal/channel/config_test.go` only if needed

**Interfaces:**
- `barkConfig` gains `Group string`, `Level string`; `parseBarkConfig` resolves defaults `notify-hub` and `active`.
- `barkPayload` gains `Group string \`json:"group"\``, `Level string \`json:"level"\``.
- Constants `defaultBarkGroup = "notify-hub"`, `defaultBarkLevel = "active"`, `maxBarkGroupChars = 256`; allowed level helper/validation.

- [ ] **Step 1: Update/add failing unit tests** in `bark_test.go` for defaults, custom trimmed group/level, blank defaults, group over 256 runes, control chars, each valid level, invalid levels, and payload fields; adjust old unknown-field test to use a truly unknown field.
- [ ] **Step 2: Run `go test ./internal/channel ./internal/model`** and confirm new expectations fail before implementation.
- [ ] **Step 3: Implement** config fields/defaults/validation and payload fields in `internal/channel/bark.go`.
- [ ] **Step 4: Run `go test ./internal/channel ./internal/model`** and confirm pass.
- [ ] **Step 5: Commit** Bark sender changes and tests.

### Task 2: HTTP API and Redaction Coverage

**Files:**
- Modify: `internal/httpapi/bark_test.go`
- Modify: `internal/channel/redact_test.go` only if needed

**Interfaces:**
- Uses existing channel handlers; config accepts `group`/`level`; redaction keeps `device_key=***` and returns group/level; PATCH preserves key while updating group/level.

- [ ] **Step 1: Update tests** to create/validate custom group/level, reject invalid level/group, verify defaults/omitted semantics, and PATCH preserve `device_key` while changing group/level; replace old test treating `group` as unknown field with truly unknown field (`sound`).
- [ ] **Step 2: Run `go test ./internal/httpapi ./internal/channel ./internal/service ./internal/store`**; confirm pass after implementation (fix any handler/doc issues if found).
- [ ] **Step 3: Commit** HTTP tests and any fixes.

### Task 3: Web Console Form, Summary, and Browser E2E

**Files:**
- Modify: `web/app.js`
- Modify: `web/README.md`
- Modify: `scripts/ui_test.mjs`

**Interfaces:**
- Field IDs: `#channel-bark-group` (default `notify-hub`), `#channel-bark-level` (select `active`/`passive`/`timeSensitive`/`critical`, default `active`).
- `readChannelConfig('bark')` reads group/level defaults and `device_key` write-only preservation.
- Summary shows URL, `group=...`, `level=...`, `device_key=***`.

- [ ] **Step 1: Add browser E2E assertions** in `scripts/ui_test.mjs`: default group/level on create, saved values in response/summary, edit pre-fill and update group/level/timeout while leaving device_key blank.
- [ ] **Step 2: Implement UI fields/reader/summary** in `web/app.js`; update `web/README.md`.
- [ ] **Step 3: Validate** JS syntax/Chromium flow if available locally, then `node --check web/app.js` or equivalent compile check.
- [ ] **Step 4: Commit** UI and browser E2E changes.

### Task 4: Docker E2E Coverage

**Files:**
- Modify: `scripts/e2e_test.py`

**Interfaces:**
- Mock Bark `/push` unchanged; create/PATCH config includes group/level; send asserts payload has device_key/title/body/group/level.

- [ ] **Step 1: Update E2E assertions** for custom group/level, PATCH preservation of device_key with group/level changes, and exact 5-field payload.
- [ ] **Step 2: Run `python3 -m py_compile scripts/e2e_test.py`** and `python3 scripts/e2e_test.py --build` (with proxy for image pulls).
- [ ] **Step 3: Commit** E2E changes.

### Task 5: Documentation, Verification, and PR

**Files:**
- Modify: `README.md`, `AGENTS.md`, `docs/api.md`, `docs/design.md`, `docs/integration.md`, `docs/operations.md` as needed.

- [ ] **Step 1: Document** Bark `group` (default `notify-hub`, max 256, no control chars), `level` (default `active`, allowed values, critical alert caveat), request JSON 5 fields, compatibility/defaults for existing channels, and UI summary.
- [ ] **Step 2: Run** `make check`, `make test-race`, `make scripts-test`, `make release-check`, `git diff --check`, and E2E; verify no real domain/key placeholders.
- [ ] **Step 3: Review diff**, commit docs, push `feat/bark-group-level` via `with-coding-bot`, open PR to `main`; do not approve/merge/release/deploy unless instructed.
