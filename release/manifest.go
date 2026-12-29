package release

import (
	"os"
	"strings"
)

// ServedAssetDir is where ttyd's shared assets live on the box. The lobby's
// content-hashed chunks land here, and clipboard-upload serves them from its
// exact-path whitelist.
const ServedAssetDir = "/usr/local/share/ttyd/assets"

// File is one file the package installs.
type File struct {
	// Src is the path within the built staging tree.
	Src string
	// Dest is the absolute path on the box.
	Dest string
	Mode os.FileMode
	// Validate marks a file that is checked for syntactic validity before it is
	// installed, because installing a broken one is worse than not installing.
	Validate bool
	// Unmanaged marks a binary no unit runs — invoked per-request or per-turn
	// rather than supervised.
	Unmanaged bool
	// Conffile marks a file dpkg must treat as configuration: an operator's
	// local edit survives the upgrade, and a package that changes the shipped
	// version prompts with a diff instead of overwriting.
	Conffile bool
}

// Tree is a directory the package installs whole. It is for content whose file
// list is decided by a tool rather than written down: the browser host's
// node_modules is whatever npm ci resolves from the committed lockfile, a few
// hundred files that change with every dependency bump. tl-pkg copies it with
// StageTree.
//
// Nothing watches a tree. A unit that depended on one would restart on no
// change of its own, so a tree is for files a process reads when it starts.
type Tree struct {
	// Src is the directory within the built staging tree. The build assembles
	// it; it does not exist in a checkout.
	Src string
	// Dest is the absolute directory on the box.
	Dest string
}

// ConfigPath is the one file an operator edits. Every unit sources it as an
// EnvironmentFile, and systemd expands environment variables in ExecStart, so
// ttyd's -H reads the same value the Go services do.
const ConfigPath = "/etc/terminal-lobby.conf"

// DefaultConfig is what the package ships at ConfigPath. It names every
// variable, including the ones a given install is not using, because the
// alternative is finding them in source.
//
// TL_PROXY_SECRET ships commented out on purpose: writing a live value here
// without the proxy also sending it would refuse every request after the next
// restart.
func DefaultConfig() string {
	return `# terminal-lobby configuration.
#
# Every service reads this file (systemd EnvironmentFile), including ttyd,
# whose -H flag expands ${TL_AUTH_HEADER} from here. Restart the units after
# editing: systemctl restart ttyd tmux-api file-api session-events skills-api agent-api
#
# This file belongs to the package and is replaced when the defaults change.
# Put YOUR settings in /etc/terminal-lobby.local.conf instead: the units read
# it second, so it wins on any key it sets, and dpkg never prompts about it.

# Which request header carries the username, set by whatever reverse proxy
# authenticates in front of the lobby. The default is what oauth2-proxy, Caddy,
# Cloudflare Access and Tailscale emit.
#   Authentik:  X-Authentik-Username
#   Others:     X-Forwarded-User, X-Remote-User
TL_AUTH_HEADER=X-Forwarded-User

# A shared secret the proxy must also send, in X-TL-Proxy-Secret. Unset means
# the check is off: any caller that can reach the ports below may send
# TL_AUTH_HEADER and be treated as that user. Set this AND configure your proxy
# to send it in the same change, or the next restart refuses every request.
#
# It covers the five HTTP services (7683 clipboard-upload, 7684 tmux-api, 7685
# session-events, 7686 file-api, 7688 skills-api) and nothing else. ttyd on
# 7681 has no way to check a second header, so the secret does not reach the
# one port that hands out a shell: keep 7681 reachable from the proxy alone,
# via TL_BIND below or a firewall rule.
#TL_PROXY_SECRET=

# Per-caller credentials, for callers that are programs rather than browsers.
# One per line, three whitespace-separated fields, # comments and blanks
# ignored:
#
#   <name>  sha256:<digest of the token>  <os-user>
#   muse    sha256:968726b2020eef753e51fe3e971009e7e105b5d244ce66232d9154519d021c2a  wizard
#
# The file holds the DIGEST of each token and never the token. Mint a token
# where it is going to live (Vault, the caller's own configuration), then
# write its digest here:
#
#   printf %s "$TOKEN" | sha256sum
#
# That is what makes the file safe to have on disk. The services run as an
# ordinary account, so this file must be readable by that account, and
# everything else running as that account reads it too. A digest is worth
# nothing to a reader. A token would be worth every request its caller can
# make.
#
# Own it as root: chown root:<the group the services run as>, then chmod 0640.
# An account that owns the file can append a line, and a line names any
# terminal account on the box, so a file the service account owns is ignored
# rather than trusted.
#
# A request carrying "Authorization: Bearer <token>" is that credential's OS
# user, and sends neither the header above nor the secret above. Issuing is
# adding a line; revoking one caller is deleting its line, which costs no
# other caller anything. The named OS user must already be a terminal account.
#
# Rules that make a line, or the whole file, count for nothing: a presented
# token under 32 characters, a second field that is not a sha256 digest, a
# field that will not parse, a file the world can read or the group can write,
# or a file the service account owns. A skipped line is named by its number in
# the service log. With no credentials at all the feature is off, and a
# request carrying a bearer takes the header path exactly as it did before.
#
# One port takes nothing else. agent-api on 8710, the machine-facing API,
# refuses every route under /v1 that carries no bearer, and strips the header
# and the secret before it reads identity, so an empty file leaves it running
# and serving nobody. TL_BIND is shared, so widening the bind to reach it from
# somewhere else opens 7681 and 7683-7688 in the same change. Set
# TL_PROXY_SECRET then too.
#
# Unset means the path shown.
#TL_BEARER_TOKENS=/etc/terminal-lobby-tokens

# auto  multi-user when /etc/ttyd-user-map exists, single-user otherwise
# on    force multi-user (needs the user map and the sudoers grant)
# off   force single-user: everything runs as the invoking user, no sudo
TL_MULTI_USER=auto

# Listen address for the services, ttyd included, whose unit passes this to
# ttyd's -i. The default keeps the ports off the network, and that is the whole
# of what it buys. It is not a boundary between the accounts ON this box: every
# OS user here reaches loopback and nothing checks where a request came from, so
# on a multi-user box a local account can send TL_AUTH_HEADER and be treated as
# any mapped user until TL_PROXY_SECRET is set. Set the secret whenever
# TL_MULTI_USER resolves to true, whatever this is narrowed to.
#
# Widen it to 0.0.0.0 when the proxy lives somewhere else, an ingress in a
# cluster say, and set TL_PROXY_SECRET in the same change, because a service
# reachable from the network trusts TL_AUTH_HEADER from anything that reaches
# it. Widening also opens 7681, which the secret cannot cover.
TL_BIND=127.0.0.1

# How stalled the box has to be before the lobby says so. tmux-api reads
# /proc/pressure every 10 seconds and reports one "This machine" row on the
# Network page in Settings; these are the lines where that row stops reading
# "Fine". Each is a percentage of the last 10 MINUTES that tasks spent stalled
# waiting for the resource: for CPU, time at least one task was waiting; for IO
# and memory, time every non-idle task was.
#
# They ship commented out, so the values shown are the binary's own defaults and
# a later release that recalibrates them reaches this box. Uncomment a line to
# pin it.
#
# Where they came from: 696 hours of one devvm's own history. Each line lands
# near 1% of a month on its own, and the three together would have made that row
# amber for 17 of those 696 hours, 2.44% of the time. That is one machine's
# distribution and probably not yours; IO stalls on that box 4.5 times more
# often than CPU does. They are percentages of time rather than counts, so a
# four-core laptop reads on the same scale as a 32-core box rather than sitting
# permanently amber. If the row goes amber more often than you will read it,
# raise the line naming the resource; if it stayed quiet through an hour that
# felt slow, lower it. Reading /proc/pressure yourself over a week is what tells
# you which.
#TL_HEALTH_CPU_PCT=10
#TL_HEALTH_IO_PCT=50
#TL_HEALTH_MEM_PCT=10

# The second line per resource. Above it the panel says the machine is very busy
# rather than busy, which is the difference between "may feel slow" and "is slow
# right now". These are calibrated per resource as well, at 1.17 to 2.50 hours a
# month each, rather than as a multiple of the lines above: twice IO's 50% is
# 100%, and 100% is the ceiling of a stall rate, so IO could never have reached
# the tier. A value that is not ABOVE its own line above is refused, and that
# resource then reports busy and never very busy.
#TL_HEALTH_CPU_VERY_PCT=20
#TL_HEALTH_IO_VERY_PCT=70
#TL_HEALTH_MEM_VERY_PCT=20

# Any of the six that is not a percentage above 0 and up to 100 is logged and
# ignored in favour of the default; the service still starts. On a kernel with
# no /proc/pressure, older kernels and some container runtimes, none of them is
# read at all: the row falls back to load average per core and memory headroom,
# says on screen that it has, and calls the box busy above one runnable task per
# core.

# Idle compaction (ADR-0054). A lobby session whose context is at least
# TL_IDLE_COMPACT_MIN_TOKENS is compacted while it is quiet, shortly before its
# prompt cache expires, so the person who comes back later sends a summary and
# not the whole conversation. Claude compacts 5 minutes before the expiry it
# reports, and only on a one-hour cache. pi compacts after the delay below on
# any cache lifetime, because its compaction never reads the prompt cache.
# session-events passes the setting to Claude and pi. Restart session-events
# after a change.
#
# TL_IDLE_COMPACT is on unless it is off, false, 0 or no. A token count that is
# not a positive integer, or a delay that is not a positive Go duration, is
# logged and the default stands.
#TL_IDLE_COMPACT=on
#TL_IDLE_COMPACT_MIN_TOKENS=100000
#TL_PI_IDLE_COMPACT_AFTER=55m

# Each user's own T3 Code server (ADR-0046). tmux-api lists a user's T3 threads
# beside their tmux sessions and starts, renames and archives them; agent-api
# forwards callers' MCP calls to it. Both find the server's port in
# /etc/t3-serve/dispatch.json, and need these three only for links and
# defaults.
#
# TL_T3_DOMAIN is the parent of each user's public T3 host, t3-<user>.<domain>,
# which a thread's "Open in T3" link points at. TL_T3_HOSTS names the users
# whose host does not follow that pattern, as user=host pairs separated by
# commas. A malformed TL_T3_HOSTS is logged and the default host is used for
# everyone.
#TL_T3_DOMAIN=viktorbarzin.me
TL_T3_HOSTS=wizard=t3.viktorbarzin.me

# The users whose New session starts Claude in T3 rather than in a tmux session,
# until they choose otherwise in Settings > Sessions. Separated by commas.
# Everyone else starts Claude in tmux and is offered "New in T3". A user listed
# here who has no T3 server starts in tmux.
TL_T3_DEFAULT_USERS=wizard,ancamilea

# Product analytics and error reports (docs/adr/0048-usage-events-reach-the-
# event-pipeline.md). All off unless set, and nothing leaves the box unless
# TELEMETRY_ENVIRONMENT is production. With a Write key, the usage events a
# person causes are also sent, in the Segment spec, to the Event pipeline at
# TELEMETRY_HOST, which takes the base URL (the client appends /v1/batch).
# SENTRY_DSN reports server errors and panics to a Sentry-compatible server.
# The services write their log lines as JSON with OpenTelemetry field names
# whatever is set here.
#TELEMETRY_WRITE_KEY=
#TELEMETRY_HOST=https://lobby.example.com/_t/e
#TELEMETRY_ENVIRONMENT=production
#SENTRY_DSN=

# The header carrying the caller's analytics Person id. Authentik's outpost
# sends the hashed user id here. Read for analytics only, never for access.
#TL_PERSON_HEADER=X-Authentik-Uid
`
}

// Check is one verification probe: a URL on the box and the status it must
// answer. Health endpoints are unauthenticated by design; the 401 probes assert
// that an authed surface still refuses an unauthenticated request, because a
// surface that answers 200 without credentials is worse than one that is down.
type Check struct {
	Unit       string
	Name       string
	URL        string
	WantStatus int
	// Advisory takes away this probe's power to revert the package, and
	// nothing else: it still runs, still prints when it fails, and still
	// counts in terminal_lobby_verify_failed_probes.
	//
	// A revert downgrades terminal-lobby and holds it, so a failed probe stops
	// every later deploy of every other service in the package until someone
	// unholds it by hand. That is the right price for a service a person's
	// session runs through, and the wrong one for a service whose absence
	// nobody notices. Set it only where a failure means "this one service is
	// not answering", never where it means "the box is broken".
	Advisory bool
}

// Manifest is what the package contains and what watches it. Both halves of the
// pipeline read this: the build to lay the package out, the box to decide what
// to restart.
type Manifest struct {
	Files []File
	// Trees are directories installed whole, beside Files.
	Trees []Tree
	Units []Unit
	// AssetPayload is where the content-hashed chunks travel inside the package.
	// They are copied into ServedAssetDir by the maintainer script rather than
	// installed by dpkg: dpkg removes files a new version stops shipping, and a
	// tab on the previous build — or a rollback — still requests the old names.
	AssetPayload string
	// External lists paths a unit watches that another package installs.
	//
	// It is the narrow case: watched, so a restart depends on it. The wider
	// list of things this package depends on without installing them —
	// including the two that run as root — is PrivilegedDeps.
	External []string
	// Checks is what the box runs after installing, to decide whether to keep
	// the version or revert to the previous one.
	Checks []Check
	// Enable is the units to enable, not merely restart. Restarting a unit that
	// was never enabled starts it exactly once; enabling is what brings the box
	// back after a reboot.
	Enable []string
	// Retire is units this package USED to ship and no longer does, as
	// systemctl patterns (a template's instances need the `@*` form).
	//
	// Deleting a unit from Files is only half of a removal. dpkg removes the
	// files a new version stops shipping, but nothing stops the service that
	// is running from them: measured on this box 2026-09-19, `tl-t3-sync@wizard`
	// was loaded, active and running while the upgrade that removed
	// tl-t3-sync@.service was being written. Left alone it keeps running from
	// an unlinked binary until someone notices or the box reboots, its
	// enablement symlink in multi-user.target.wants dangles, and every later
	// daemon-reload warns about a unit with no file.
	//
	// An entry earns its place for ONE release — the first that no longer
	// ships the unit — and can go once every box has taken it. Harmless to
	// leave: the teardown is `|| true` all the way down and a pattern matching
	// nothing does nothing.
	Retire []string
}

// ExternalFile reports whether a watched path is installed by another package.
func (m Manifest) ExternalFile(dest string) bool {
	for _, e := range m.External {
		if e == dest {
			return true
		}
	}
	return false
}

// Package describes terminal-lobby. It carries the application at one version,
// which is what makes a frontend/backend version skew unreachable.
//
// The patched terminal server and the image viewer are separate packages: they
// are slow to build, almost never change, and CI's hot path should not pay for
// them. They arrive as declared dependencies.
var Package = Manifest{
	AssetPayload: "/usr/share/terminal-lobby/assets",
	// Enabled, not just restarted: a unit that was only ever restarted does not
	// come back after a reboot.
	Enable: []string{
		"ttyd", "tmux-api", "clipboard-upload",
		// Before its service: the socket owns port 7685, and the service
		// takes it at start (Unit.Socket).
		"session-events.socket",
		"session-events", "file-api", "skills-api",
		// The machine-facing port. Enabled like the rest, and it is the
		// credentials file rather than the unit that decides whether it can do
		// anything. With none written, every /v1 request is refused.
		"agent-api",
		"clipboard-cleanup.timer",
		// A long-running service rather than a timer: the comparison is between
		// consecutive looks, so the previous snapshot has to survive the tick.
		"tl-session-watch",
	},
	// The T3 bridge and its syncer are gone (ADR-0029). This is the release
	// that stops them: the files go with the manifest entries above, and the
	// running instance goes here.
	//
	// The two public-link terminal servers went when links stopped carrying a
	// terminal (ADR-0041); postinst also removes their account and sudo grant.
	//
	// The T3 view's sidecar and the daily check of its pin went when T3 Code
	// became the host of its own sessions (ADR-0046).
	Retire: []string{
		"tl-t3-sync@*.service", "ttyd-link-ro.service", "ttyd-link-rw.service",
		"tl-t3-view.service", "tl-t3-upstream-check.timer", "tl-t3-upstream-check.service",
	},
	External: []string{"/usr/local/bin/ttyd"},
	Checks: []Check{
		{Unit: "tmux-api", Name: "tmux-api /health", URL: "http://127.0.0.1:7684/health", WantStatus: 200},
		{Unit: "tmux-api", Name: "tmux-api /whoami refuses anonymous", URL: "http://127.0.0.1:7684/whoami", WantStatus: 401},
		{Unit: "clipboard-upload", Name: "clipboard-upload /health", URL: "http://127.0.0.1:7683/health", WantStatus: 200},
		{Unit: "clipboard-upload", Name: "clipboard-upload /list refuses anonymous", URL: "http://127.0.0.1:7683/list", WantStatus: 401},
		{Unit: "session-events", Name: "session-events /health", URL: "http://127.0.0.1:7685/health", WantStatus: 200},
		{Unit: "session-events", Name: "session-events /events refuses anonymous", URL: "http://127.0.0.1:7685/events/probe", WantStatus: 401},
		{Unit: "file-api", Name: "file-api /health", URL: "http://127.0.0.1:7686/health", WantStatus: 200},
		{Unit: "file-api", Name: "file-api /files/list refuses anonymous", URL: "http://127.0.0.1:7686/files/list", WantStatus: 401},
		{Unit: "skills-api", Name: "skills-api /health", URL: "http://127.0.0.1:7688/health", WantStatus: 200},
		{Unit: "skills-api", Name: "skills-api /skills refuses anonymous", URL: "http://127.0.0.1:7688/skills", WantStatus: 401},
		// agent-api refuses anonymously for a different reason than its five
		// siblings do. They refuse a request carrying no identity header; this
		// one refuses anything without a per-caller bearer, having first
		// stripped the header and the shared secret. A release that broke that
		// strip would leave a port where the browser path answers for a
		// program, so the refusal probe is worth more here than elsewhere.
		//
		// Both are advisory, and 8710 is why. It is the one port the package
		// holds outside its own block -- the other seven services sit at 7681
		// and 7683-7689, and nothing else on a devvm goes looking there, while
		// 8710 is in the range a shared box hands to whoever asked first. The
		// `python3 -m http.server <port>` a person runs to look at a rendered
		// page is the common case; eight such listeners were live between 8130
		// and 8933 on this box when these two probes were written. agent-api
		// ends main with log.Fatal(ListenAndServe()), so a taken port leaves
		// nothing here to answer and both probes fail.
		//
		// The release is fine in that case, and a revert would not fix it: it
		// downgrades to a version that does not ship agent-api at all and then
		// holds the package, stopping every later deploy of ttyd, tmux-api and
		// the SPA until a human runs `apt-mark unhold`. Nobody's session
		// depends on this port, and nothing answers on it until a credential is
		// written in TL_BEARER_TOKENS, so it does not get to make that call.
		// What still reports a broken one: the FAILED line tl-apply prints,
		// terminal_lobby_verify_failed_probes, and tl-reconcile naming the unit
		// INACTIVE after the deploy.
		{Unit: "agent-api", Name: "agent-api /health", URL: "http://127.0.0.1:8710/health", WantStatus: 200, Advisory: true},
		{Unit: "agent-api", Name: "agent-api /v1/conversations refuses anonymous", URL: "http://127.0.0.1:8710/v1/conversations", WantStatus: 401, Advisory: true},
		// Reports stale rather than up once ticks stop, so a watcher that is
		// running but no longer looking fails the release check instead of
		// passing it. It carries no authed surface, so there is no refusal to
		// assert alongside it.
		{Unit: "tl-session-watch", Name: "tl-session-watch /health", URL: "http://127.0.0.1:7689/health", WantStatus: 200},
		// ttyd is launched with -H X-authentik-username, so an unauthenticated
		// request is refused by the proxy-auth layer with 407, not 401. Verified
		// against the live service rather than assumed.
		//
		// The probe is loopback, and ttyd now listens where TL_BIND says. Both
		// values a box actually carries — the shipped 127.0.0.1 and the 0.0.0.0
		// an off-host proxy needs — include loopback. A TL_BIND naming one
		// specific address would not, and this probe would have to follow it
		// there.
		{Unit: "ttyd", Name: "ttyd refuses anonymous", URL: "http://127.0.0.1:7681/", WantStatus: 407},
		// The public-link visitor page (ADR-0041), served to people who are not
		// signed in. A broken /s/ is a broken link for everyone holding one.
		{Unit: "clipboard-upload", Name: "clipboard-upload serves the link page", URL: "http://127.0.0.1:7683/s/", WantStatus: 200},
	},
	Files: []File{
		{Src: "bin/tmux-api", Dest: "/usr/local/bin/tmux-api", Mode: 0o755},
		{Src: "bin/clipboard-upload", Dest: "/usr/local/bin/clipboard-upload", Mode: 0o755},
		{Src: "bin/session-events", Dest: "/usr/local/bin/session-events", Mode: 0o755},
		{Src: "bin/file-api", Dest: "/usr/local/bin/file-api", Mode: 0o755},
		{Src: "bin/skills-api", Dest: "/usr/local/bin/skills-api", Mode: 0o755},
		{Src: "bin/agent-api", Dest: "/usr/local/bin/agent-api", Mode: 0o755},
		{Src: "bin/tl-session-watch", Dest: "/usr/local/bin/tl-session-watch", Mode: 0o755},
		// Each session's playwright MCP server (ADR-0035). Claude Code starts
		// it per session over stdio, so no unit runs it, and a new version
		// reaches each session the next time it starts.
		{Src: "bin/tl-browser", Dest: "/usr/local/bin/tl-browser", Mode: 0o755, Unmanaged: true},
		// Invoked by ttyd per WebSocket, by sessions, and by tmux-api via sudo.
		{Src: "devvm/tmux-attach.sh", Dest: "/usr/local/bin/tmux-attach.sh", Mode: 0o755, Unmanaged: true},
		{Src: "devvm/tmux-user-attach", Dest: "/usr/local/bin/tmux-user-attach", Mode: 0o755, Unmanaged: true},
		{Src: "devvm/tmux-user-dirlist", Dest: "/usr/local/bin/tmux-user-dirlist", Mode: 0o755, Unmanaged: true},
		{Src: "devvm/tmux-user-setfacl", Dest: "/usr/local/bin/tmux-user-setfacl", Mode: 0o755, Unmanaged: true},
		{Src: "devvm/tmux-restore-user", Dest: "/usr/local/bin/tmux-restore-user", Mode: 0o755, Unmanaged: true},
		{Src: "devvm/tmux-persist-forget", Dest: "/usr/local/bin/tmux-persist-forget", Mode: 0o755, Unmanaged: true},
		{Src: "devvm/show-image", Dest: "/usr/local/bin/show-image", Mode: 0o755, Unmanaged: true},
		// `tmux ls` with the title beside the id, for a shell. A command and
		// not the shell alias ADR-0019 first described: an alias misses
		// `ssh box tls`, scripts, and anyone on a shell it was not written for.
		{Src: "devvm/tls", Dest: "/usr/local/bin/tls", Mode: 0o755, Unmanaged: true},
		{Src: "devvm/claude-tmux-state", Dest: "/usr/local/bin/claude-tmux-state", Mode: 0o755, Unmanaged: true},
		// Claude Code's statusLine slot, run once a render by the CLI. Shipped
		// here and wired by whoever owns the machine's Claude configuration —
		// the same split ADR-0001 established for the state dot.
		{Src: "devvm/tl-usage-record", Dest: "/usr/local/bin/tl-usage-record", Mode: 0o755, Unmanaged: true},
		// pi's counterpart of claude-tmux-state and tl-usage-record: it stamps the state dot and
		// posts spend from inside pi. pi loads it per session, from the link the
		// provisioner puts in each roster user's ~/.pi/agent/extensions/.
		{Src: "devvm/pi-extension.js", Dest: "/usr/share/terminal-lobby/pi-extension.js", Mode: 0o644, Unmanaged: true},
		{Src: "devvm/clipboard-store-clean", Dest: "/usr/local/bin/clipboard-store-clean", Mode: 0o755},

		{Src: "share/index.html", Dest: "/usr/local/share/ttyd/index.html", Mode: 0o644},
		// The public-link visitor page, served by clipboard-upload at /s/.
		{Src: "share/link.html", Dest: "/usr/local/share/ttyd/link.html", Mode: 0o644},

		// The endpoint the self-update healer polls to learn a version shipped.
		// Generated at stamp time; without it no open tab ever updates itself
		// again. There were two until 2026-09-05, the second being the framed
		// terminal page's own stamp.
		{Src: "share/build-id", Dest: "/usr/local/share/ttyd/build-id", Mode: 0o644},

		// The PWA surface, served by clipboard-upload from an exact-path
		// whitelist -- a missing file here is a 404 the client cannot route around.
		//
		// It comes from frontend-v2/public/ since 2026-09-06. There were two
		// copies of all five files before that, byte-identical and with nothing
		// enforcing it: frontend-v2/public/ is what vite copies into dist/, so it
		// is the one the dev server serves, the frontend tests drive and the
		// container image ships (Dockerfile: COPY frontend-v2/dist/ into
		// /usr/local/share/ttyd/), while this manifest installed the frontend/
		// copy into the .deb. A service worker fix landed in one of them reached
		// the browser and never reached a device, and no build step compared them.
		// One source now, so there is nothing left to drift.
		{Src: "frontend-v2/public/sw.js", Dest: "/usr/local/share/ttyd/sw.js", Mode: 0o644},
		{Src: "frontend-v2/public/manifest.webmanifest", Dest: "/usr/local/share/ttyd/manifest.webmanifest", Mode: 0o644},
		{Src: "frontend-v2/public/icon-192.png", Dest: "/usr/local/share/ttyd/icon-192.png", Mode: 0o644},
		{Src: "frontend-v2/public/icon-512.png", Dest: "/usr/local/share/ttyd/icon-512.png", Mode: 0o644},
		{Src: "frontend-v2/public/icon-512-maskable.png", Dest: "/usr/local/share/ttyd/icon-512-maskable.png", Mode: 0o644},

		{Src: "frontend/fonts/dm-sans-latin-wght-normal.woff2", Dest: "/usr/local/share/ttyd/fonts/dm-sans-latin-wght-normal.woff2", Mode: 0o644},
		{Src: "frontend/fonts/JetBrainsMono-Regular.woff2", Dest: "/usr/local/share/ttyd/fonts/JetBrainsMono-Regular.woff2", Mode: 0o644},
		{Src: "frontend/fonts/JetBrainsMono-Bold.woff2", Dest: "/usr/local/share/ttyd/fonts/JetBrainsMono-Bold.woff2", Mode: 0o644},
		{Src: "frontend/fonts/JetBrainsMono-Italic.woff2", Dest: "/usr/local/share/ttyd/fonts/JetBrainsMono-Italic.woff2", Mode: 0o644},
		{Src: "frontend/fonts/JetBrainsMono-BoldItalic.woff2", Dest: "/usr/local/share/ttyd/fonts/JetBrainsMono-BoldItalic.woff2", Mode: 0o644},
		{Src: "frontend/fonts/tl-symbols.woff2", Dest: "/usr/local/share/ttyd/fonts/tl-symbols.woff2", Mode: 0o644},

		// Shared tmux UX, and the per-user units the session pool runs. Marked
		// unwatched: they are read at session start and by `systemctl --user`,
		// not by a system service this package restarts.
		// The one file an operator edits. Conffile so a local header name or
		// secret survives every upgrade; Unmanaged because no unit runs it,
		// though every unit sources it.
		{Src: "devvm/terminal-lobby.conf", Dest: ConfigPath, Mode: 0o644, Unmanaged: true, Conffile: true},
		// The only command the deploy SSH key may run. Unmanaged: no unit runs
		// it, the forced command does.
		{Src: "devvm/tl-reconcile", Dest: "/usr/local/bin/tl-reconcile", Mode: 0o755, Unmanaged: true},
		// Renders /etc/terminal-lobby.users into the identity map and the sudo
		// grant, for boxes with no roster. Unmanaged: an operator runs it, no
		// unit does, and it refuses to run where a roster owns those files.
		{Src: "bin/tl-users", Dest: "/usr/local/bin/tl-users", Mode: 0o755, Unmanaged: true},
		// The declaration's TEMPLATE, not the declaration. It lands beside the
		// real path rather than on it: shipping content to
		// /etc/terminal-lobby.users would make the package a writer of identity
		// data, which is the thing that revoked two users' terminals.
		{Src: "devvm/terminal-lobby.users.template", Dest: "/usr/share/terminal-lobby/terminal-lobby.users.template", Mode: 0o644, Unmanaged: true},
		// The two sudo grants, as references beside the users template and for
		// the same reason. Both name accounts, so both are rendered on the box
		// and neither is installed onto its live path. Grants says who writes
		// each one.
		{Src: "devvm/sudoers.d-ttyd-users.template", Dest: "/usr/share/terminal-lobby/sudoers.d-ttyd-users.template", Mode: 0o644, Unmanaged: true},
		{Src: "devvm/sudoers.d-tl-reconcile.template", Dest: "/usr/share/terminal-lobby/sudoers.d-tl-reconcile.template", Mode: 0o644, Unmanaged: true},
		{Src: "devvm/tmux.conf.system", Dest: "/etc/tmux.conf", Mode: 0o644, Unmanaged: true},
		{Src: "devvm/tl-pool-warm@.service", Dest: "/etc/systemd/user/tl-pool-warm@.service", Mode: 0o644, Unmanaged: true},
		// The ceiling over one user's browsers together. A vendor user unit,
		// so it goes under /usr/lib rather than /etc, where an operator's
		// override in /etc/systemd/user/tl-browser.slice.d/ still wins. Each
		// user's systemd instance loads it the first time tl-browser starts a
		// scope with --slice=tl-browser.slice.
		{Src: "devvm/tl-browser.slice", Dest: "/usr/lib/systemd/user/tl-browser.slice", Mode: 0o644, Unmanaged: true},
		// The ceiling on one browser. tl-browser asks for it on the command
		// line; this drop-in is what makes it hold where a box-wide scope.d
		// drop-in sets a looser MemoryMax on every user scope.
		{Src: "devvm/tl-browser-scope-cap.conf", Dest: "/usr/lib/systemd/user/tl-browser-.scope.d/60-tl-browser-cap.conf", Mode: 0o644, Unmanaged: true},

		{Src: "devvm/ttyd.service", Dest: "/etc/systemd/system/ttyd.service", Mode: 0o644},
		{Src: "devvm/tmux-api.service", Dest: "/etc/systemd/system/tmux-api.service", Mode: 0o644},
		{Src: "devvm/clipboard-upload.service", Dest: "/etc/systemd/system/clipboard-upload.service", Mode: 0o644},
		{Src: "devvm/session-events.service", Dest: "/etc/systemd/system/session-events.service", Mode: 0o644},
		{Src: "devvm/session-events.socket", Dest: "/etc/systemd/system/session-events.socket", Mode: 0o644},
		{Src: "devvm/file-api.service", Dest: "/etc/systemd/system/file-api.service", Mode: 0o644},
		{Src: "devvm/skills-api.service", Dest: "/etc/systemd/system/skills-api.service", Mode: 0o644},
		{Src: "devvm/agent-api.service", Dest: "/etc/systemd/system/agent-api.service", Mode: 0o644},
		{Src: "devvm/clipboard-cleanup.service", Dest: "/etc/systemd/system/clipboard-cleanup.service", Mode: 0o644},
		{Src: "devvm/clipboard-cleanup.timer", Dest: "/etc/systemd/system/clipboard-cleanup.timer", Mode: 0o644},
		{Src: "devvm/tl-session-watch.service", Dest: "/etc/systemd/system/tl-session-watch.service", Mode: 0o644},

		// The grant every attach depends on. visudo -cf gates it, because a
		// malformed grant locks every user out of every session.
		// The sudo grant is NOT shipped. It is per-box identity data owned by
		// the roster, and installing a repository copy revokes the grants of
		// every user that copy has forgotten. devvm/sudoers.d-ttyd-users.template
		// is the reference; postinst still validates the live file before
		// counting the install as done.
	},
	// The browser host tl-browser starts on a session's first browser call:
	// host.mjs, its lib/, the package files and the production node_modules.
	// The launcher's compiled-in default points here. The build assembles the
	// directory (packaging/build-deb.sh), because node_modules is not in git.
	Trees: []Tree{
		{Src: "tl-browser-host", Dest: "/usr/lib/terminal-lobby/tl-browser-host"},
		// The lobby's Claude mod (ADR-0036), laid out as the directory
		// marketplace Claude Code's managed settings name: its manifest under
		// .claude-plugin/ and the plugin under plugins/terminal-lobby/. Claude
		// treats a mod as the organisation's only when it loads in place from
		// a directory only an administrator can write, which a package-owned
		// path under /usr/share is. Each Claude loads it at start, so a new
		// version reaches a session the next time it starts.
		{Src: "claude-plugins", Dest: "/usr/share/terminal-lobby/claude-plugins"},
	},
	// ttyd watches the terminal server binary, which ttyd-devvm installs; that
	// package restarts it when it upgrades. It is listed here so a change to the
	// lobby page or to its own unit still restarts it.
	//
	// There is no ttyd-ro: the read-only tier was retired in 58f6ee0.
	Units: []Unit{
		{Name: "ttyd", Files: []string{
			"/usr/local/bin/ttyd",
			"/usr/local/share/ttyd/index.html",
			"/etc/systemd/system/ttyd.service",
		}},
		{Name: "tmux-api", Files: []string{
			"/usr/local/bin/tmux-api",
			"/etc/systemd/system/tmux-api.service",
		}},
		{Name: "clipboard-upload", Files: []string{
			"/usr/local/bin/clipboard-upload",
			"/etc/systemd/system/clipboard-upload.service",
		}},
		// systemd holds 7685 for it (devvm/session-events.socket), so a
		// restart never leaves the port for another account to take: the
		// Claude mods send their hellos there and run the commands that come
		// back.
		{Name: "session-events", Socket: "session-events.socket", Files: []string{
			"/usr/local/bin/session-events",
			"/etc/systemd/system/session-events.service",
			"/etc/systemd/system/session-events.socket",
		}},
		{Name: "file-api", Files: []string{
			"/usr/local/bin/file-api",
			"/etc/systemd/system/file-api.service",
		}},
		{Name: "skills-api", Files: []string{
			"/usr/local/bin/skills-api",
			"/etc/systemd/system/skills-api.service",
		}},
		{Name: "agent-api", Files: []string{
			"/usr/local/bin/agent-api",
			"/etc/systemd/system/agent-api.service",
		}},
		{Name: "clipboard-cleanup.timer", Files: []string{
			"/etc/systemd/system/clipboard-cleanup.service",
			"/etc/systemd/system/clipboard-cleanup.timer",
			"/usr/local/bin/clipboard-store-clean",
		}},
		{Name: "tl-session-watch", Files: []string{
			"/usr/local/bin/tl-session-watch",
			"/etc/systemd/system/tl-session-watch.service",
		}},
	},
}

// LocalConfigPath is where local settings go. The units read it after
// ConfigPath, so it wins on any key it sets, and it is deliberately NOT a
// conffile: the package never replaces it, and dpkg never prompts about it.
const LocalConfigPath = "/etc/terminal-lobby.local.conf"

// MigrateConfigSnippet runs once in postinst. Its whole job is the upgrade
// where a box already serving users on the Authentik header takes a package
// whose compiled default is X-Forwarded-User: without it, every user is locked
// out at the next restart.
//
// The presence of a user map is what identifies such a box — a fresh install
// has none, and the compiled default is right there. An override that already
// exists is the operator's, and is never touched.
//
// TL_LOCAL_CONF and TL_USER_MAP are overridable so the test can run this
// against a fake root rather than asserting on the text of it.
//
// The path below is a literal rather than authuser.DefaultMapPath because this
// is shell text the package SHIPS, not Go the package runs, and the packaging
// module does not otherwise depend on the identity gate. It is defined in
// authuser/resolve.go and the two must agree.
const MigrateConfigSnippet = `
: "${TL_LOCAL_CONF:=/etc/terminal-lobby.local.conf}"
: "${TL_USER_MAP:=/etc/ttyd-user-map}"

if [ ! -e "$TL_LOCAL_CONF" ] && [ -e "$TL_USER_MAP" ]; then
  cat > "$TL_LOCAL_CONF" <<'TLEOF'
# Written once, when terminal-lobby first shipped a configurable identity
# header and found this box already running multi-user. Before that the header
# name was compiled in as X-Authentik-Username; the package default is now
# X-Forwarded-User, so this preserves what your proxy already sends.
#
# Yours to edit. The package replaces /etc/terminal-lobby.conf on upgrade and
# never touches this file.
TL_AUTH_HEADER=X-Authentik-Username

# This box was already serving before TL_BIND had a default, and its proxy is
# not on this host, so narrowing to 127.0.0.1 would take the lobby down. Set to
# what it was.
TL_BIND=0.0.0.0

# Which leaves the ports open to anything that can route here: with no secret,
# the identity header alone says which user a request acts as, and the caller
# writes that header. Closing it takes two halves, in this order — have the
# proxy send X-TL-Proxy-Secret: <value>, then uncomment this line with the same
# value and restart. Doing it the other way round refuses every request in
# between, which is why the package cannot set it for you.
#TL_PROXY_SECRET=
TLEOF
  chmod 0644 "$TL_LOCAL_CONF"
  echo "terminal-lobby: pinned TL_AUTH_HEADER=X-Authentik-Username in $TL_LOCAL_CONF (existing multi-user box)"
  echo "terminal-lobby: TL_BIND=0.0.0.0 in $TL_LOCAL_CONF leaves 7681, 7683-7688 and 8710 open to the network; set TL_PROXY_SECRET there and have your proxy send X-TL-Proxy-Secret" >&2
  echo "terminal-lobby: 8710 is agent-api, which the secret does not cover; it refuses every request until a credential is written in TL_BEARER_TOKENS" >&2
fi
`

// PostinstScript is the postinst template tl-pkg installs. It lives here,
// beside the manifest it acts on, so the tests can run and assert on it.
// PostinstScript installs the chunks additively, validates the sudo grant, then hands
// over to tl-apply for restart, verification and the revert decision.
const PostinstScript = `#!/bin/sh
set -e
[ "$1" = "configure" ] || exit 0

# A malformed sudo grant locks every user out of every session, so it is checked
# before it counts as installed. A single-user install has no grant at all — it
# never runs sudo — so its absence is not a failure.
if [ -e /etc/sudoers.d/ttyd-users ] && ! visudo -cf /etc/sudoers.d/ttyd-users >/dev/null; then
  echo "terminal-lobby: /etc/sudoers.d/ttyd-users is malformed; refusing to configure" >&2
  exit 1
fi

# The deploy grant, same treatment. It is the file behind the forced command on
# the deploy key, so a malformed one takes away the way this box is updated —
# and the update that would repair it. Absent on a box that takes no CI deploys.
if [ -e /etc/sudoers.d/tl-reconcile ] && ! visudo -cf /etc/sudoers.d/tl-reconcile >/dev/null; then
  echo "terminal-lobby: /etc/sudoers.d/tl-reconcile is malformed; refusing to configure" >&2
  exit 1
fi

# Units this package used to ship. dpkg has already deleted their files by the
# time this runs, which is exactly why they are stopped BY NAME here: a service
# started from a binary that no longer exists keeps running until someone
# notices, and systemctl disable cannot clean up a want whose unit file has
# gone, so the symlinks are removed by hand. Every step is best-effort — a
# pattern that matches nothing is not a failure, and neither is a box that
# never had it.
for unit in UNITS_TO_RETIRE; do
  systemctl stop "$unit" >/dev/null 2>&1 || true
  systemctl disable "$unit" >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/*.wants/$unit
done

# What the retired public-link terminal servers left behind (ADR-0041): their
# sudo grant and the tl-link account they ran as. After the loop above, so the
# units are stopped and nothing still runs as tl-link when it is removed.
rm -f /etc/sudoers.d/tl-link /usr/share/terminal-lobby/sudoers.d-tl-link.template
if getent passwd tl-link >/dev/null; then
  userdel tl-link >/dev/null 2>&1 || true
fi

# What the retired T3 upstream check left behind (ADR-0046): its metric file.
# Left in place it stops getting newer and infra's staleness alert fires on it.
rm -f /var/lib/node_exporter/textfile/tl-t3-upstream.prom

# What the first agent inbox left behind (ADR-0052): the key that signed its
# reply tokens. The stored inbox has no tokens, so the key is a secret nothing
# reads any more. dpkg has already deleted /usr/local/bin/tl-inbox.
rm -f /var/lib/agent-api/inbox.key

MIGRATE_CONFIG

# Chunks are copied, never synced: old hashed names must stay valid for tabs on
# the previous build and for a rollback.
#
# install(1), not cp -a: payload files carry their BUILD mtime, and preserving it
# means the prune below deletes the chunks it just installed whenever the package
# is older than the window -- which is exactly the revert path.
mkdir -p /usr/local/share/ttyd/assets
if [ -d /usr/share/terminal-lobby/assets ]; then
  for f in /usr/share/terminal-lobby/assets/*; do
    [ -e "$f" ] || continue
    install -m 0644 "$f" /usr/local/share/ttyd/assets/
  done
  # Pruned by age of INSTALL, which install(1) has just set to now.
  find /usr/local/share/ttyd/assets -type f -mtime +14 -delete 2>/dev/null || true
fi

# daemon-reload can transiently time out under heavy devvm load; both deploy
# scripts retried once and so does this. Without the retry, set -e aborts
# postinst before anything is restarted and dpkg leaves the package half-configured.
systemctl daemon-reload || { sleep 3; systemctl daemon-reload; }

# Every running user manager, so it sees the user units this package ships:
# the session browser's slice and its scope cap (ADR-0035). A user manager reads
# drop-ins when it loads, and on a box where users linger it can run for weeks,
# so without this the browser's memory ceiling would wait for each user's next
# fresh login. Best effort: a manager that does not answer is not a reason to
# fail the upgrade.
for dir in /run/user/*/systemd; do
  uid="${dir#/run/user/}"; uid="${uid%/systemd}"
  [ -S "$dir/private" ] || continue
  systemctl --user -M "$uid@" daemon-reload >/dev/null 2>&1 || true
done

# Enabling, not just restarting: a unit that was only ever restarted does not
# come back after a reboot. Idempotent, and run every time so a unit that was
# stopped or never enabled comes up even when its bytes did not change.
#
# On the release that first ships a socket unit, starting it here fails: the
# previous version's service still holds the port. tl-apply below stops that
# service, starts the socket and starts the new service on it.
for unit in UNITS_TO_ENABLE; do
  systemctl enable --now "$unit" >/dev/null 2>&1 || true
done

# Set when reverting: the previous version has already been verified, and
# re-running the check from inside a revert risks a loop.
[ -n "$TL_SKIP_VERIFY" ] && exit 0

# Restart what changed and verify. A failed verify does NOT revert from here:
# dpkg still holds its lock, so a nested apt-get would deadlock. tl-apply arms a
# oneshot unit instead, which runs once dpkg has released the transaction.
/usr/lib/terminal-lobby/tl-apply apply
`

// PostrmScript is the postrm template tl-pkg installs, rendered by
// RenderPostrm.
//
// A port systemd holds for one of this version's services (Unit.Socket) has
// to be let go of when dpkg moves to a version below this one. That version
// may predate the socket: its service binds the port itself, and with pid 1
// still holding the port it could never start. The revert after a failed
// verify is exactly that move. postrm is the one script of this version that
// runs on the way, after the incoming files are unpacked and before the
// incoming postinst starts anything.
//
// Every downgrade counts, not only one to a version without the socket: when
// this runs dpkg has not yet deleted the files the incoming version drops
// (measured with dpkg 1.22 on scratch packages), so it cannot tell the two
// apart. A version that ships the socket enables and starts it again in its
// own postinst, so guessing wide costs the seconds a revert already takes.
// An upgrade, the case on every deploy, leaves the socket alone.
const PostrmScript = `#!/bin/sh
set -e
case "$1" in
  upgrade)
    dpkg --compare-versions "$2" lt "PACKAGE_VERSION" || exit 0
    ;;
  remove|purge) ;;
  *) exit 0 ;;
esac

# Disabled while its unit file still exists for systemctl to read, then
# stopped, which stops its service too (Requires=). Best effort: a box that
# never had the socket is not a reason to fail the downgrade.
for unit in SOCKET_UNITS; do
  systemctl disable "$unit" >/dev/null 2>&1 || true
  systemctl stop "$unit" >/dev/null 2>&1 || true
done
exit 0
`

// RenderPostrm fills PostrmScript in for one version of the package.
func RenderPostrm(version string) string {
	var socks []string
	for _, u := range Package.Units {
		if u.Socket != "" {
			socks = append(socks, u.Socket)
		}
	}
	post := strings.Replace(PostrmScript, "SOCKET_UNITS", strings.Join(socks, " "), 1)
	return strings.Replace(post, "PACKAGE_VERSION", version, 1)
}

// ConffilesContent is DEBIAN/conffiles: the paths dpkg must treat as
// configuration. Marking a File as a conffile in the manifest is only half of
// it — dpkg reads this list, and a path absent from it is overwritten on every
// upgrade regardless of what the manifest says.
//
// LocalConfigPath is deliberately not here. postinst writes it, and a conffile
// written by a maintainer script shows up as locally modified on every later
// upgrade, which is the prompt the two-file split exists to avoid.
func ConffilesContent() string {
	var b strings.Builder
	for _, f := range Package.Files {
		if f.Conffile {
			b.WriteString(f.Dest)
			b.WriteString("\n")
		}
	}
	return b.String()
}
