# Send-Key Context Endpoint Design

## Intent

Provide a single read-only endpoint that lets a caller holding a send key discover the key metadata, owning application, bound task route, and enabled route channels. Remove the old `GET /api/v1/send/channels` endpoint because its channel information is subsumed by the new endpoint.

## Endpoint

`GET /api/v1/send/context`

- Auth: send key only (`X-API-Key` / Bearer). Admin API key or Web session returns `403 forbidden`.
- Invalid, expired, deleted key or disabled owning application returns `401` via existing auth middleware.
- Valid key always returns `200` even if route is unbound, unavailable, or disabled.
- Response fields:
  - `key_id`, `key_name`, `key_hint`, `expires_at`
  - `application_id`, `application_name`
  - `route_id`, `route_name`, `route_enabled`
  - `channels`: enabled channels bound to the route when the route is enabled, each `{id, name, type, min_severity}`; empty array when route is disabled/unbound/unavailable or has no enabled bound channels.
- Never returns full key, key hash, channel config, or unrelated routes.
- Request to old `/api/v1/send/channels` returns `404` (removed, no compatibility alias).

## Behavior Details

- Valid enabled route: `route_enabled=true`, `channels` filtered to active/enabled channels in route binding order or stable stored order (same filtering as prior send channel view).
- Disabled route: return route ID/name with `route_enabled=false`, `channels=[]`.
- Unbound legacy key (empty `route_id`) or missing/foreign route: `route_id` preserves stored value (empty for unbound), `route_name=""` unless resolved route belongs to key application, `route_enabled=false`, `channels=[]`.
- Leave `POST /api/v1/notifications` unchanged; its route errors remain `403 route_not_configured` / `route_unavailable` / `route_disabled`.

## Other Endpoints Scan

No other API endpoints are merged. Admin CRUD/list endpoints, notifications/export, session, probes, metrics, and `POST /notifications` have distinct auth scopes or side effects.

## Non-Goals

- No change to admin APIs other than removing the admin behavior of `/send/channels` along with the endpoint.
- No database migration or version bump in the implementation change.
- No Web UI changes needed; channel listing for admin remains `GET /api/v1/channels`.

## Compatibility

Removing `/send/channels` is an intentional breaking API change approved by the maintainer. Downstream senders must use `GET /api/v1/send/context` and read the `channels` array; `POST /notifications` is unaffected.
