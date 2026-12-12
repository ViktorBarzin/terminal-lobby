# Terminal Lobby Constitution

## Core Principles

### Every request runs as its own OS user
The proxy's identity header names the person, and `/etc/ttyd-user-map` maps that name to one OS user. Each service acts only as that user, and file access stays inside that user's home. A shared session is reached as its owner, only through a grant the owner made.

### Runnable by anyone, not only on this box
The lobby must install and run outside this homelab. The identity header's name, the port and the auth mode are configuration (`TL_AUTH_HEADER`, `TL_PORT`, `TL_BASIC_AUTH`), and a single-user install needs nothing beyond them. Nothing may require Authentik or any other service of this homelab.

### The box installs a versioned package
Terminal Lobby reaches a machine as a Debian package built off-infra, and the box installs and upgrades it itself (ADR-0013). There are no hand-run deploy scripts. A failed install rolls back to the previous package.

### The lobby lists every session a user has
A session is a tmux session of one OS user, or a T3 thread that the user's own `t3 serve` hosts. The lobby lists and manages both, and it reaches T3 only through T3's documented MCP endpoint (ADR-0046). The lobby renders its own terminal in its own document (ADR-0020), and a transcript shows what people said, not the harness's bookkeeping (ADR-0018).

### Shared rules live in one Go module
A rule that two services need, such as identity, session I/O or the attachment store, lives in one shared module under the repo root and is joined with a `replace` edge. Services do not copy it.

### Test first, against the suites CI runs
Go code is tested with the standard library and table tests, and the frontend with Vitest. Every Go module passes `gofmt`, `go vet` and `go test -race`, and `frontend-v2` passes its typecheck, biome, knip and tests. No lint or type suppressions.

Working rules for agents live in CONTRIBUTING.md; this file holds only what a plan for this repo must respect.

**Version**: 1.0.0 | **Ratified**: 2026-12-12 | **Last Amended**: 2026-12-12
