# Contract: T3 hosts (infra)

## Browser route (`t3-<user>.viktorbarzin.me`, `t3.viktorbarzin.me` for wizard)

Response headers after the ingress:

| Header | Value |
|---|---|
| `Content-Security-Policy` | `frame-ancestors https://terminal.viktorbarzin.me` (exists, `stacks/t3code/main.tf:148`) |
| `X-Frame-Options` | absent (new: `customResponseHeaders = { "X-Frame-Options" = "" }`) |

Authentik forward-auth still admits only the owner and the roster's `t3_guests` (`adapter.frame-allowed`, `mode.admin-act-as`).

## `t3-dispatch`

| Request | Today | After |
|---|---|---|
| `Sec-Fetch-Dest: iframe`, T3 session lapsed | passes to T3, which shows its pairing page | re-pairs, as for `document` |
| First visit, auto-pair | 302 to `/` | 302 to the requested URI |

## Guest route (new IngressRoute per user)

| Path | Auth | Upstream |
|---|---|---|
| `/guest` (exact) | none | `t3-serve-<user>` |
| `/api/guest/` (prefix) | none | `t3-serve-<user>` |
| `/assets/` (prefix) | none | `t3-serve-<user>` |
| everything else | Authentik, owner only | `t3-dispatch`, unchanged |

T3 itself checks the share id, expiry and guest name on every guest call (`guest.t3-only-guest-paths`).

## Probe (`stacks/t3code/probe.py`)

Alerts when T3's own CSP is not exactly `frame-ancestors 'none'`, or when an owner deep link `/<environmentId>/<threadId>` stops answering 200 with T3's client.
