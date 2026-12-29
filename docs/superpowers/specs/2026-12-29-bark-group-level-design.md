# Bark `group` / `level` Channel Config Design

## Intent

Allow administrators to configure Bark's notification grouping (`group`) and interruption level (`level`) on each Bark channel, with safe defaults (`group=notify-hub`, `level=active`), without changing the notify-hub send API or affecting downstream senders.

## Scope

- Add optional `group` and `level` fields to Bark channel `config`.
- Effective defaults when omitted or blank:
  - `group`: `notify-hub`
  - `level`: `active`
- Send `group` and `level` in Bark `POST /push` JSON alongside `device_key`, `title`, `body`.
- Validate:
  - `group`: trimmed; blank -> `notify-hub`; at most 256 Unicode characters; no control characters.
  - `level`: trimmed; blank -> `active`; one of `active`, `passive`, `timeSensitive`, `critical`.
- Web console Bark form: `group` text input defaulting to `notify-hub`, `level` select defaulting to `active`; edit pre-fills saved values; list summary shows effective group/level and masked `device_key`.
- Existing Bark channels without these fields keep working and use defaults at runtime; no DB migration.
- Update unit, HTTP, Docker E2E, browser E2E, and docs.

## Non-Goals

- No route-level/binding-level override or message-level callback override.
- No automatic mapping from notify-hub `severity` to Bark `level`.
- No changes to downstream `POST /api/v1/notifications` request/response contract, send keys, routing, idempotency, or skip behavior.
- No database migration and no version bump in this change.

## Approaches Considered

1. **Bark channel `config` (selected)**: Bark protocol-specific fields belong with `url`, `device_key`, and `timeout_seconds`; uses existing encrypted JSON config storage and type-specific validation/UI.
2. **Route-channel binding**: could let one Bark channel reuse different group/level per route, but requires a database migration and pollutes the generic route model/UI; not needed for current requirement.
3. **Global env or per-message metadata**: loses per-channel control or bypasses route policy; rejected.

## API and Redaction Semantics

- `POST /api/v1/channels` and `PATCH /api/v1/channels/{id}` accept optional `group` and `level` in Bark `config`; unknown fields remain rejected with `400`.
- `device_key` remains write-only: API responses and delivery snapshots show `***`; PATCH omitting it or passing `***` preserves the old key.
- Non-secret fields follow existing whole-config replacement semantics; an omitted `group`/`level` on PATCH resolves to its default (notify-hub/active). Existing stored configs that lack the fields resolve defaults when sending.
- The outbound request body always contains exactly `device_key`, `title`, `body`, `group`, `level`; no severity, metadata, IDs, or footers.
- `critical` level relies on iOS Critical Alerts permission; documentation notes this caveat.

## Compatibility

Downstream senders use `POST /api/v1/notifications` and are unaffected: no request field changes, no key/route changes, and they cannot set Bark group/level directly. Existing Bark channels require no edit; the first send after upgrade includes default `group=notify-hub` and `level=active`.
