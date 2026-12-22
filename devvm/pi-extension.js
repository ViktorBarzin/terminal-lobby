// terminal-lobby's extension for pi (https://pi.dev), the third harness the
// lobby starts beside Claude Code and Codex
// (docs/plans/2026-09-25-pi-harness-design.md).
//
// Shipped by the terminal-lobby package to
// /usr/share/terminal-lobby/pi-extension.js and linked into each roster user's
// ~/.pi/agent/extensions/terminal-lobby.js by the provisioner. Plain
// JavaScript, so pi loads it without a TypeScript transpile.
//
// What it does, by pi event:
//
//   session_start          apply the launch model and thinking level handed
//                          over in TL_PI_MODEL / TL_PI_THINKING (once per
//                          process), stamp `done`, stamp the model details
//   project_trust          stamp `awaiting`; decide nothing, so pi still asks
//   agent_start            stamp `running`, stop the idle timer
//   agent_settled          stamp `done`, post the conversation's running totals,
//                          start the idle timer
//   input                  stop the idle timer; the input goes on untouched
//   ui_prompt_start/_end   stamp `awaiting`, then `running` or `done`; the
//                          idle timer stops, and outside a turn starts again
//                          for what is left of the delay since the settle
//   model_select,
//   thinking_level_select  re-stamp the model details
//   session_compact        post the totals, stop the idle timer: pi compacted
//   before_agent_start     add the org policy as a system prompt section
//   session_shutdown       stop the idle timer; on `quit` only: post the final
//                          totals, stamp `clear`
//
// And on pi's shared event bus (pi.events), pi-subagents' background runs:
// subagent:async-started and subagent:async-complete.
//
// Idle compaction (specs/003-idle-compaction): a session that stays quiet for
// the delay session-events hands back in its usage-post reply is compacted
// with ctx.compact, so the next return sends a summary instead of rewriting
// the whole conversation into a cold cache, when its context is at least the
// reply's threshold. At most once between two turns, never with
// a notice, and each outcome is posted to session-events, which logs it. No
// reply, or a reply that does not say on, means no timer at all. When the timer
// fires, the totals are posted again, marked settingOnly when they have not
// moved so session-events records no reading, and the fresh reply decides, so
// turning the feature off reaches a session whose timer is already running.
// pi's cache lifetime does not matter here: pi sends its summary request with
// caching off and the conversation as text, so a compaction costs the same on
// a warm or a cold cache (compact.uncached-any-ttl). pi reports the session
// idle while a pi-subagents background run goes on, so the extension follows
// those runs on pi's event bus and skips as busy while one of this session's
// is still out (compact.idle-means-quiet).
//
// State goes through the same claude-tmux-state script Claude Code's hooks run,
// with empty stdin, so a pi session writes the @claude_state option the lobby's
// consumers already read. The model details go into PANE options:
// @tl_pi_model (provider/id), @tl_pi_thinking, and @tl_pi_levels, the levels
// the current model supports. The running cost goes into @tl_usage_cost, the
// pane option Claude's statusLine recorder keeps.
//
// The contract with pi:
//   - The factory has no side effects. Extensions also load for `pi
//     --list-models` and in print, JSON and RPC modes, and nothing may run there.
//   - The lobby integration acts only in pi's interactive TUI mode inside tmux
//     (ctx.mode "tui" and TMUX_PANE set). The org policy applies in every mode,
//     since it is the same policy for every pi a roster user runs.
//   - Every tmux call runs one at a time on a single promise chain, so two
//     quick stamps cannot land out of order.
//   - Every failure is silent. A broken extension must never break pi: every
//     handler catches everything and returns normally.

import fs from "node:fs";
import http from "node:http";
import https from "node:https";
import os from "node:os";

// The overrides exist for the tests and the dev harness, the same rationale as
// tl-usage-record's TL_USAGE_ENDPOINT: a test run must not stamp through the
// installed script, read the machine's policy or post into the production
// store. Nothing in production sets them.
const STATE_SCRIPT = process.env.TL_PI_STATE_SCRIPT || "/usr/local/bin/claude-tmux-state";
const ORG_POLICY = process.env.TL_PI_ORG_POLICY || "/etc/pi/org-policy.md";
const USAGE_ENDPOINT = process.env.TL_PI_USAGE_ENDPOINT || "http://localhost:7685/hooks/pi-usage";
const IDLE_COMPACT_ENDPOINT = process.env.TL_PI_IDLE_COMPACT_ENDPOINT || "http://localhost:7685/hooks/pi-idle-compact";

// Pi's thinking levels, in pi's order (pi-ai's EXTENDED_THINKING_LEVELS).
const LEVELS = ["off", "minimal", "low", "medium", "high", "xhigh", "max"];

// The system prompt section the org policy goes into. Pi wraps a section in a
// tag of its own name, and a name must match /^[a-z][a-z0-9_-]*$/.
const POLICY_SECTION = "org_policy";

// How long one tmux call may take, and how long a quit waits for the last
// stamps and the final post before letting pi exit anyway.
const EXEC_TIMEOUT_MS = 5000;
const SHUTDOWN_WAIT_MS = 2000;
const POST_TIMEOUT_MS = 3000;
// A reply longer than this is not one session-events sends.
const MAX_REPLY_CHARS = 64 * 1024;

// The longest delay setTimeout keeps; a longer one would fire at once.
const MAX_TIMER_MS = 2 ** 31 - 1;

// Idle compaction stays off until a usage-post reply turns it on.
const IDLE_COMPACT_OFF = Object.freeze({ enabled: false, minTokens: 0, afterMs: 0 });

// The pi-subagents background runs still out in this pi process: run id to
// the session that started it. Pi loads the module afresh for every runtime
// (/new, /resume, /fork, /reload), and a run outlives a /reload, so the map
// lives on globalThis, which only the process outlives.
const BACKGROUND_RUNS = Symbol.for("terminal-lobby.pi.backgroundRuns");
// What pi-subagents emits on pi.events when a background run starts, and when
// its result has been delivered.
const RUN_STARTED = "subagent:async-started";
const RUN_COMPLETE = "subagent:async-complete";

export default function terminalLobby(pi) {
	// Per runtime. Pi rebuilds the extension runtime for /reload, /new, /resume
	// and /fork, and calls this factory again, so nothing here outlives one
	// session. The launch choice is kept once per PROCESS instead, by taking it
	// out of the environment when it is applied.
	let chain = Promise.resolve();
	let inTurn = false;
	let lastPosted = "";

	// Idle compaction. config comes from the last usage-post reply. quiet counts
	// the moments the session stopped being quiet, so a timer queued behind a
	// post is dropped when a turn, input or prompt came in meanwhile.
	// settledAt is when the last run settled: the idle clock and the prompt
	// cache both run from there, and a prompt sends no model request.
	// firedSinceTurn and compactedSinceTurn hold until the next turn: one
	// outcome per quiet spell, and no second compaction before a new turn.
	let config = IDLE_COMPACT_OFF;
	let idleTimer;
	let quiet = 0;
	let settledAt;
	let firedSinceTurn = false;
	let compactedSinceTurn = false;

	const pane = () => process.env.TMUX_PANE || "";
	const lobby = (ctx) => !!ctx && ctx.mode === "tui" && pane() !== "";

	// run queues one command behind every earlier one and resolves with its
	// result, or with null when it could not run. It never rejects.
	const run = (command, args) => {
		const next = chain.then(async () => {
			try {
				return await pi.exec(command, args, { cwd: "/", timeout: EXEC_TIMEOUT_MS });
			} catch {
				return null;
			}
		});
		chain = next.catch(() => null);
		return chain;
	};

	// then queues a step that is not a command (the usage post) on the same
	// chain, so it lands in order with the stamps around it.
	const then = (fn) => {
		chain = chain.then(async () => {
			try {
				await fn();
			} catch {
				// silent: see the file comment
			}
		});
		return chain;
	};

	// stamp hands claude-tmux-state its verb on argv with empty stdin. With no
	// hook_event_name on stdin the script decides by that word alone, which is
	// exactly running, done, awaiting and clear.
	const stamp = (verb) => run(STATE_SCRIPT, [verb]);

	const setOption = (name, value) =>
		value
			? run("tmux", ["set-option", "-p", "-t", pane(), "--", name, value])
			: run("tmux", ["set-option", "-p", "-u", "-t", pane(), name]);

	// sessionName is read at every post: the lobby renames a session once it
	// has a title, so a name kept from start-up would attribute the post to a
	// session that no longer exists.
	const sessionName = async () => {
		const res = await pi.exec("tmux", ["display-message", "-p", "-t", pane(), "#{session_name}"], {
			cwd: "/",
			timeout: EXEC_TIMEOUT_MS,
		});
		return (res?.stdout || "").trim();
	};

	const notify = (ctx, message) => {
		try {
			ctx?.ui?.notify(message, "warning");
		} catch {
			// silent
		}
	};

	// stampModel writes what the session is on, for the lobby's model chip.
	const stampModel = async (ctx, model) => {
		try {
			const m = model || ctx?.model;
			const ref = m ? `${m.provider}/${m.id}` : "";
			let level = "";
			try {
				level = pi.getThinkingLevel() || "";
			} catch {
				level = ctx?.thinkingLevel || "";
			}
			const levels = m ? await supportedLevels(m) : [];
			setOption("@tl_pi_model", ref);
			setOption("@tl_pi_thinking", level);
			setOption("@tl_pi_levels", levels.join(","));
		} catch {
			// silent
		}
	};

	// applyLaunchChoice puts the session on the model and thinking level picked
	// in the lobby's composer. They arrive in the environment rather than as
	// flags, because `pi --model` with a model the account no longer lists
	// exits 1 and the session would close as it opened. Here, a model pi cannot
	// resolve or has no sign-in for is a notice and the default stays.
	//
	// Taken out of the environment on first use, so a /new, /resume or /reload
	// later in the same process does not undo a switch made since, and nothing
	// pi starts inherits it.
	const applyLaunchChoice = async (ctx) => {
		const ref = process.env.TL_PI_MODEL || "";
		const level = process.env.TL_PI_THINKING || "";
		delete process.env.TL_PI_MODEL;
		delete process.env.TL_PI_THINKING;
		if (ref) {
			try {
				const slash = ref.indexOf("/");
				const model =
					slash > 0 ? ctx.modelRegistry.find(ref.slice(0, slash), ref.slice(slash + 1)) : undefined;
				if (!model) {
					notify(ctx, `terminal-lobby: pi does not know the model ${ref}, so this session stays on its default.`);
				} else if (!(await pi.setModel(model))) {
					notify(ctx, `terminal-lobby: ${model.provider} is not signed in, so this session stays on its default model.`);
				}
			} catch {
				notify(ctx, `terminal-lobby: could not switch to ${ref}, so this session stays on its default model.`);
			}
		}
		if (level) {
			try {
				if (LEVELS.includes(level)) {
					// Pi clamps a level the model does not support.
					pi.setThinkingLevel(level);
				} else {
					notify(ctx, `terminal-lobby: ${level} is not a pi thinking level.`);
				}
			} catch {
				notify(ctx, `terminal-lobby: could not set the thinking level to ${level}.`);
			}
		}
	};

	// postUsage sends the conversation's running totals to session-events and
	// stamps the running cost on the pane. Running totals rather than a delta,
	// so a lost post costs nothing once a later one lands; and nothing is sent
	// when the totals have not moved since the last post.
	const postUsage = (ctx) => then(() => sendUsage(ctx, false));

	// sendUsage is postUsage's step. `readSetting` posts unchanged totals too,
	// marked settingOnly: session-events answers with the setting and records
	// no reading, so the spend row's last activity stays where the turn left
	// it. The idle timer uses it to read the current setting. It resolves true
	// once the post was sent.
	const sendUsage = async (ctx, readSetting) => {
		const sm = ctx?.sessionManager;
		if (!sm) return false;
		const sessionId = sm.getSessionId();
		if (!sessionId) return false;
		const totals = sessionTotals(sm.getEntries());
		const m = ctx.model;
		const reading = {
			sessionId,
			model: m ? `${m.provider}/${m.id}` : "",
			costUsd: round(totals.cost),
			tokens: {
				input: totals.input,
				output: totals.output,
				cacheRead: totals.cacheRead,
				cacheWrite: totals.cacheWrite,
			},
		};
		const key = JSON.stringify(reading);
		const unchanged = key === lastPosted;
		if (unchanged && !readSetting) return false;
		lastPosted = key;
		const session = await sessionName();
		if (!unchanged) {
			await pi.exec("tmux", ["set-option", "-p", "-t", pane(), "--", "@tl_usage_cost", String(reading.costUsd)], {
				cwd: "/",
				timeout: EXEC_TIMEOUT_MS,
			});
		}
		if (!session) return false;
		const body = { user: os.userInfo().username, tmux_session: session, ...reading };
		if (unchanged) body.settingOnly = true;
		config = parseIdleCompact(await postJSON(USAGE_ENDPOINT, body));
		return true;
	};

	// disarm stops the idle timer: the session is no longer quiet.
	const disarm = () => {
		quiet++;
		clearTimeout(idleTimer);
		idleTimer = undefined;
	};

	// arm starts the idle timer for what is left of the delay since the last
	// settle, unless the session stopped being quiet since `at`, the feature is
	// off, or this quiet spell already had its outcome. With nothing left, the
	// person is about to come back or already did, and no timer starts.
	const arm = (ctx, at) => {
		if (at !== quiet || inTurn || firedSinceTurn || !lobby(ctx) || !config.enabled) return;
		if (settledAt === undefined) return;
		const left = config.afterMs - (Date.now() - settledAt);
		if (left <= 0) return;
		clearTimeout(idleTimer);
		idleTimer = setTimeout(() => fire(ctx, at), left);
		idleTimer.unref?.();
	};

	// fire posts the totals again, as a setting read when they have not moved,
	// and lets the fresh reply decide: off, or no reply, means no compaction
	// and no outcome. Then, once per quiet spell, it skips a session that is
	// busy, was compacted since its last turn or is small, and compacts the
	// rest. A failed compaction is posted and not retried. Nothing here
	// notifies the person: the compaction marker pi draws is the only sign,
	// apart from the "Compaction failed" or "Compaction cancelled" line pi
	// itself draws when a compaction fails or the person presses Esc during
	// it, which an extension cannot hide (compact.silent).
	const fire = (ctx, at) => {
		idleTimer = undefined;
		then(async () => {
			if (at !== quiet || !lobby(ctx)) return;
			const replied = await sendUsage(ctx, true);
			// A turn, input or prompt that came in during the post wins.
			if (!replied || at !== quiet || !config.enabled) return;
			decide(ctx);
		});
	};

	const decide = (ctx) => {
		try {
			firedSinceTurn = true;
			const tokens = contextTokens(ctx);
			if (!ctx.isIdle() || ctx.hasPendingMessages() || backgroundRunning(ctx)) {
				return report(ctx, "skipped", tokens, "busy");
			}
			if (compactedSinceTurn) return report(ctx, "skipped", tokens, "already-compacted");
			if (tokens < config.minTokens) return report(ctx, "skipped", tokens, "below-threshold");
			compactedSinceTurn = true;
			try {
				ctx.compact({
					onComplete: () => report(ctx, "compacted", tokens),
					onError: (error) => report(ctx, "failed", tokens, errorText(error)),
				});
			} catch (error) {
				report(ctx, "failed", tokens, errorText(error));
			}
		} catch {
			// silent: see the file comment
		}
	};

	// report posts one idle-compaction outcome to session-events, in order
	// with the stamps and usage posts around it.
	const report = (ctx, outcome, tokens, reason) =>
		then(async () => {
			const sessionId = ctx?.sessionManager?.getSessionId();
			if (!sessionId) return;
			const session = await sessionName();
			if (!session) return;
			const body = { user: os.userInfo().username, tmux_session: session, sessionId, outcome, tokens };
			if (reason) body.reason = reason;
			await postJSON(IDLE_COMPACT_ENDPOINT, body);
		});

	// pi-subagents' background runs, followed on pi's shared event bus. A
	// complete event names the run as runId, or as id in older results.
	try {
		pi.events?.on(RUN_STARTED, (data) => {
			if (typeof data?.id === "string" && data.id) backgroundRuns().set(data.id, data.sessionId);
		});
		pi.events?.on(RUN_COMPLETE, (data) => {
			const id = typeof data?.runId === "string" ? data.runId : data?.id;
			if (typeof id === "string") backgroundRuns().delete(id);
		});
	} catch {
		// silent
	}

	pi.on("session_start", async (_event, ctx) => {
		try {
			disarm();
			if (!lobby(ctx)) return;
			inTurn = false;
			await applyLaunchChoice(ctx);
			stamp("done");
			// model_select fires only on a change, so a session that starts on its
			// default model would otherwise never be stamped.
			await stampModel(ctx);
		} catch {
			// silent
		}
	});

	// The trust question pi raises for a folder with project resources. Stamping
	// awaiting is what puts the session in the sidebar's waiting group while a
	// person has to answer it. `undecided` is pi's "no opinion": the next
	// handler, then pi itself, decides, and pi asks. Returning nothing at all
	// would be reported by pi as this extension's error.
	pi.on("project_trust", (_event, ctx) => {
		try {
			if (ctx && ctx.mode === "tui" && ctx.hasUI && pane() !== "") {
				stamp("awaiting");
			}
		} catch {
			// silent
		}
		return { trusted: "undecided" };
	});

	pi.on("agent_start", (_event, ctx) => {
		try {
			disarm();
			firedSinceTurn = false;
			compactedSinceTurn = false;
			if (!lobby(ctx)) return;
			inTurn = true;
			stamp("running");
		} catch {
			// silent
		}
	});

	pi.on("agent_settled", (_event, ctx) => {
		try {
			if (!lobby(ctx)) return;
			inTurn = false;
			settledAt = Date.now();
			stamp("done");
			// The timer starts once the post's reply has said whether the
			// feature is on, and only if nothing broke the quiet meanwhile.
			const at = quiet;
			postUsage(ctx);
			then(() => arm(ctx, at));
		} catch {
			// silent
		}
	});

	// Input stops the idle timer and is otherwise left alone: returning nothing
	// is pi's "continue". Input typed during a compaction pi queues and sends
	// once the compaction ends.
	pi.on("input", () => {
		try {
			disarm();
		} catch {
			// silent
		}
	});

	pi.on("ui_prompt_start", (_event, ctx) => {
		try {
			disarm();
			if (lobby(ctx)) stamp("awaiting");
		} catch {
			// silent
		}
	});

	pi.on("ui_prompt_end", (_event, ctx) => {
		try {
			if (!lobby(ctx)) return;
			stamp(inTurn ? "running" : "done");
			arm(ctx, quiet);
		} catch {
			// silent
		}
	});

	pi.on("model_select", async (event, ctx) => {
		try {
			if (lobby(ctx)) await stampModel(ctx, event?.model);
		} catch {
			// silent
		}
	});

	pi.on("thinking_level_select", async (_event, ctx) => {
		try {
			if (lobby(ctx)) await stampModel(ctx);
		} catch {
			// silent
		}
	});

	// Usage that lands outside a turn: a /compact or a /tree summary. A
	// compaction pi ran between turns, by itself or on a /compact, also counts
	// as this quiet spell's compaction, so the lobby does not compact a second
	// time. One inside a turn (threshold or overflow) does not: the turn can
	// grow the context again before it settles.
	pi.on("session_compact", (_event, ctx) => {
		try {
			disarm();
			if (!inTurn) compactedSinceTurn = true;
			if (lobby(ctx)) postUsage(ctx);
		} catch {
			// silent
		}
	});
	pi.on("session_tree", (_event, ctx) => {
		try {
			if (lobby(ctx)) postUsage(ctx);
		} catch {
			// silent
		}
	});

	// Every mode, every turn: the org policy is the same text Claude Code and
	// Codex receive, and it applies to every pi a roster user runs. Read fresh
	// each turn, so a policy change reaches running sessions. A missing or empty
	// file is no section and no error.
	pi.on("before_agent_start", (event) => {
		try {
			const policy = fs.readFileSync(ORG_POLICY, "utf8").trim();
			if (policy && event?.systemPromptOptions?.sections) {
				event.systemPromptOptions.sections[POLICY_SECTION] = policy;
			}
		} catch {
			// silent
		}
	});

	// Only `quit` ends the session. Reload, /new, /resume and /fork replace the
	// runtime and the next session_start stamps again; clearing here would blank
	// the dot for the moment in between. The chain is awaited, briefly, because
	// pi tears the runtime down once this returns and a stamp still queued would
	// never run: `clear` is also what records the exit as deliberate, so the
	// session watcher does not report the session's disappearance as a death.
	pi.on("session_shutdown", async (event, ctx) => {
		try {
			disarm();
			if (!lobby(ctx)) return;
			postUsage(ctx);
			if (event?.reason === "quit") {
				stamp("clear");
				setOption("@tl_pi_model", "");
				setOption("@tl_pi_thinking", "");
				setOption("@tl_pi_levels", "");
			}
			await Promise.race([chain, new Promise((resolve) => setTimeout(resolve, SHUTDOWN_WAIT_MS))]);
		} catch {
			// silent
		}
	});
}

// sessionTotals adds up a conversation's usage the way pi's own session
// statistics do (AgentSession.getSessionStats): every assistant message, every
// tool result that carries usage, every `usage` entry (cache warming and the
// like), and the usage of compaction and branch summaries. All entries count,
// including history that was compacted away or left on another branch, because
// all of it was billed.
export function sessionTotals(entries) {
	const t = { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, cost: 0 };
	const add = (u) => {
		if (!u || typeof u !== "object") return;
		t.input += count(u.input);
		t.output += count(u.output);
		t.cacheRead += count(u.cacheRead);
		t.cacheWrite += count(u.cacheWrite);
		t.cost += money(u.cost && u.cost.total);
	};
	for (const e of Array.isArray(entries) ? entries : []) {
		if (!e || typeof e !== "object") continue;
		if (e.type === "usage") {
			add(e.usage);
		} else if (e.type === "compaction" || e.type === "branch_summary") {
			add(e.usage);
		} else if (e.type === "message" && e.message) {
			if (e.message.role === "assistant") add(e.message.usage);
			else if (e.message.role === "toolResult") add(e.message.usage);
		}
	}
	return t;
}

function count(n) {
	return Number.isFinite(n) && n > 0 ? Math.round(n) : 0;
}

function money(n) {
	return Number.isFinite(n) && n > 0 ? n : 0;
}

// parseIdleCompact reads the idle-compaction settings from a usage-post reply.
// Anything but enabled: true with a positive threshold and a delay setTimeout
// can keep is off, so an older session-events never turns the feature on.
function parseIdleCompact(reply) {
	const c = reply && typeof reply === "object" ? reply.idleCompact : undefined;
	if (!c || typeof c !== "object" || c.enabled !== true) return IDLE_COMPACT_OFF;
	const { minTokens, afterMs } = c;
	if (!(Number.isFinite(minTokens) && minTokens > 0)) return IDLE_COMPACT_OFF;
	if (!(Number.isFinite(afterMs) && afterMs > 0 && afterMs <= MAX_TIMER_MS)) return IDLE_COMPACT_OFF;
	return { enabled: true, minTokens, afterMs };
}

// backgroundRuns is the process's map of pi-subagents runs still out.
function backgroundRuns() {
	if (!(globalThis[BACKGROUND_RUNS] instanceof Map)) globalThis[BACKGROUND_RUNS] = new Map();
	return globalThis[BACKGROUND_RUNS];
}

// backgroundRunning says whether a background run this session started is
// still out. pi-subagents names a run's session by its session file, or by
// its id when it has no file; a run that names none counts for every session.
function backgroundRunning(ctx) {
	const sm = ctx?.sessionManager;
	const owner = sm?.getSessionFile?.() ?? sm?.getSessionId?.();
	for (const session of backgroundRuns().values()) {
		if (!session || session === owner) return true;
	}
	return false;
}

// contextTokens is the context size pi reports, or 0 when it does not know.
function contextTokens(ctx) {
	const usage = typeof ctx.getContextUsage === "function" ? ctx.getContextUsage() : undefined;
	return count(usage?.tokens);
}

function errorText(error) {
	const text = error instanceof Error ? error.message : String(error ?? "");
	return text || "compaction failed";
}

// round keeps a sum of floats from reading 0.41250000000000003 on the pane.
function round(n) {
	return Math.round(n * 1e6) / 1e6;
}

// supportedLevels is the thinking levels a model offers, from pi-ai's own
// getSupportedThinkingLevels when the module resolves, and from the same rule
// written out when it does not: a model without reasoning has only `off`, a
// level its thinkingLevelMap maps to null is not offered, and xhigh and max
// exist only where the map names them.
let piAi;
export async function supportedLevels(model) {
	if (piAi === undefined) {
		try {
			piAi = await import("@earendil-works/pi-ai");
		} catch {
			piAi = null;
		}
	}
	try {
		if (piAi && typeof piAi.getSupportedThinkingLevels === "function") {
			const levels = piAi.getSupportedThinkingLevels(model);
			if (Array.isArray(levels) && levels.length > 0) return levels.filter((l) => LEVELS.includes(l));
		}
	} catch {
		// fall through to the written-out rule
	}
	if (!model || !model.reasoning) return ["off"];
	const map = model.thinkingLevelMap || {};
	return LEVELS.filter((level) => {
		const mapped = map[level];
		if (mapped === null) return false;
		if (level === "xhigh" || level === "max") return mapped !== undefined;
		return true;
	});
}

// postJSON sends one body and resolves with the parsed JSON reply, or null for
// a 204, a non-2xx status, a body that is not JSON or a failed request. It
// never rejects. node:http rather than fetch, because pi may install a global
// proxy dispatcher for its own traffic, and a post to this machine's loopback
// must not leave through it.
function postJSON(url, body) {
	return new Promise((resolve) => {
		try {
			const u = new URL(url);
			const lib = u.protocol === "https:" ? https : u.protocol === "http:" ? http : null;
			if (!lib) return resolve(null);
			const data = Buffer.from(JSON.stringify(body));
			const req = lib.request(
				u,
				{
					method: "POST",
					headers: { "Content-Type": "application/json", "Content-Length": data.length },
					timeout: POST_TIMEOUT_MS,
				},
				(res) => {
					const ok = res.statusCode >= 200 && res.statusCode < 300 && res.statusCode !== 204;
					let text = "";
					res.setEncoding("utf8");
					res.on("data", (chunk) => {
						if (ok && text.length < MAX_REPLY_CHARS) text += chunk;
					});
					res.on("end", () => {
						if (!ok) return resolve(null);
						try {
							resolve(JSON.parse(text));
						} catch {
							resolve(null);
						}
					});
					res.on("error", () => resolve(null));
				},
			);
			req.on("timeout", () => req.destroy());
			req.on("error", () => resolve(null));
			req.end(data);
		} catch {
			resolve(null);
		}
	});
}
