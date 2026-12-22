// @vitest-environment node
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { ExecResult, PiApi } from "../../devvm/pi-extension";

/**
 * devvm/pi-extension.js runs inside pi, not in the browser. It lives beside the
 * other devvm hooks and is tested here because this is the repository's
 * JavaScript test runner; vitest.config.ts already lets tests reach siblings.
 *
 * The extension reads its endpoints from the environment when the module loads,
 * so they are set before the import: a test must never stamp through the
 * installed claude-tmux-state, read the machine's org policy, or post into the
 * production spend store or session-events.
 */

type Handler = (event: unknown, ctx: unknown) => unknown;
type Mod = typeof import("../../devvm/pi-extension");

interface Call {
  command: string;
  args: string[];
}

// pi's shared event bus (pi.events), which PiApi does not describe.
interface PiEvents {
  on(channel: string, handler: (data: unknown) => void): () => void;
  emit(channel: string, data: unknown): void;
}

const dir = fs.mkdtempSync(path.join(os.tmpdir(), "pi-ext-test-"));
const policyPath = path.join(dir, "org-policy.md");
// The usage posts and the idle-compaction outcome posts, by route.
const posts: Record<string, unknown>[] = [];
const outcomes: Record<string, unknown>[] = [];
// What the fake session-events answers a usage post with: a JSON body, or null
// for the 204 an older session-events sends.
const enabledReply = { idleCompact: { enabled: true, minTokens: 100000, afterMs: 30 } };
let usageReply: unknown = enabledReply;
let server: http.Server;
let mod: Mod;

beforeAll(async () => {
  server = http.createServer((req, res) => {
    let body = "";
    req.on("data", (c) => {
      body += c;
    });
    req.on("end", () => {
      if (req.url === "/hooks/pi-idle-compact") {
        outcomes.push(JSON.parse(body));
        res.statusCode = 204;
        res.end();
        return;
      }
      posts.push(JSON.parse(body));
      if (usageReply === null) {
        res.statusCode = 204;
        res.end();
        return;
      }
      res.setHeader("Content-Type", "application/json");
      res.end(JSON.stringify(usageReply));
    });
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const addr = server.address();
  const port = typeof addr === "object" && addr ? addr.port : 0;
  process.env.TL_PI_STATE_SCRIPT = "/test/claude-tmux-state";
  process.env.TL_PI_ORG_POLICY = policyPath;
  process.env.TL_PI_USAGE_ENDPOINT = `http://127.0.0.1:${port}/hooks/pi-usage`;
  process.env.TL_PI_IDLE_COMPACT_ENDPOINT = `http://127.0.0.1:${port}/hooks/pi-idle-compact`;
  mod = await import("../../devvm/pi-extension.js");
});

afterAll(async () => {
  await new Promise<void>((resolve) => server.close(() => resolve()));
  fs.rmSync(dir, { recursive: true, force: true });
});

// fakePi records every handler and every command, and answers tmux's
// display-message with a session name.
// Its event bus is the one extensions share, which pi-subagents announces its
// background runs on.
function fakePi() {
  const handlers = new Map<string, Handler>();
  const listeners = new Map<string, ((data: unknown) => void)[]>();
  const calls: Call[] = [];
  const models: unknown[] = [];
  let level = "medium";
  const pi: PiApi & { events: PiEvents } = {
    on(event, handler) {
      handlers.set(event, handler);
    },
    events: {
      on(channel, handler) {
        listeners.set(channel, [...(listeners.get(channel) ?? []), handler]);
        return () => {
          listeners.set(
            channel,
            (listeners.get(channel) ?? []).filter((h) => h !== handler),
          );
        };
      },
      emit(channel, data) {
        for (const h of listeners.get(channel) ?? []) h(data);
      },
    },
    async exec(command, args): Promise<ExecResult> {
      calls.push({ command, args });
      const stdout = args[0] === "display-message" ? "tl-1234\n" : "";
      return { stdout, stderr: "", code: 0 };
    },
    async setModel(model) {
      models.push(model);
      return true;
    },
    getThinkingLevel: () => level,
    setThinkingLevel(l) {
      level = l;
    },
  };
  const fire = (event: string, payload: unknown, ctx: unknown) =>
    handlers.get(event)?.(payload, ctx);
  return { pi, handlers, calls, models, fire, emit: pi.events.emit, level: () => level };
}

const sonnet = {
  provider: "anthropic",
  id: "claude-sonnet-5",
  reasoning: true,
  thinkingLevelMap: {},
};

interface CompactOptions {
  onComplete?: (result: unknown) => void;
  onError?: (error: Error) => void;
}

function tuiCtx(entries: unknown[] = []) {
  return {
    mode: "tui",
    hasUI: true,
    model: sonnet,
    ui: { notify: () => {} },
    modelRegistry: {
      find: (provider: string, id: string) =>
        provider === "anthropic" && id === "claude-sonnet-5" ? sonnet : undefined,
    },
    sessionManager: { getSessionId: () => "sess-1", getEntries: () => entries },
    isIdle: () => true,
    hasPendingMessages: () => false,
    getContextUsage: (): { tokens: number | null } | undefined => ({ tokens: 0 }),
    compact: (_options?: CompactOptions) => {},
  };
}

// idleCtx is a lobby session that has gone quiet with `tokens` in its context.
// Its compact spy finishes the compaction on the next tick, or fails it when
// `fail` is set, the way pi calls back after ctx.compact returns. Each test
// names its own session, so an outcome a slower earlier test posts late is
// never counted twice.
function idleCtx(sessionId: string, tokens: number | null, fail?: string) {
  const notify = vi.fn();
  const compact = vi.fn((options?: CompactOptions) => {
    setTimeout(() => {
      if (fail) options?.onError?.(new Error(fail));
      else options?.onComplete?.({ tokensBefore: tokens });
    }, 0);
  });
  // Some usage, so the first settle in a runtime posts and reads a reply.
  const entries = [
    {
      type: "message",
      message: { role: "assistant", usage: { input: sessionId.length, output: 1 } },
    },
  ];
  const ctx = {
    ...tuiCtx(entries),
    ui: { notify },
    sessionManager: {
      getSessionId: () => sessionId,
      getSessionFile: () => `/sessions/${sessionId}.jsonl`,
      getEntries: () => entries,
    },
    getContextUsage: () => ({ tokens }),
    compact,
  };
  return { ctx, compact, notify };
}

const outcomesFor = (sessionId: string) => outcomes.filter((o) => o.sessionId === sessionId);

// settle waits for the extension's promise chain, which the handlers do not
// return, to drain.
const settle = () => new Promise((resolve) => setTimeout(resolve, 50));

const stamps = (calls: Call[]) =>
  calls.filter((c) => c.command === "/test/claude-tmux-state").map((c) => c.args[0]);
const paneOption = (calls: Call[], name: string) =>
  calls
    .filter((c) => c.command === "tmux" && c.args.includes(name))
    .map((c) => c.args[c.args.length - 1]);

describe("sessionTotals", () => {
  it("adds assistant, tool result, usage and summary entries, and skips the rest", () => {
    const u = (input: number, cost: number) => ({
      input,
      output: 1,
      cacheRead: 2,
      cacheWrite: 3,
      cost: { total: cost },
    });
    const totals = mod.sessionTotals([
      { type: "message", message: { role: "assistant", usage: u(10, 0.1) } },
      { type: "message", message: { role: "toolResult", usage: u(5, 0.05) } },
      { type: "message", message: { role: "user", usage: u(1000, 9) } },
      { type: "usage", usage: u(1, 0.01) },
      { type: "compaction", usage: u(2, 0.02) },
      { type: "branch_summary", usage: u(3, 0.03) },
      { type: "custom", usage: u(1000, 9) },
      null,
      "junk",
    ]);
    expect(totals.input).toBe(21);
    expect(totals.output).toBe(5);
    expect(totals.cacheRead).toBe(10);
    expect(totals.cacheWrite).toBe(15);
    expect(totals.cost).toBeCloseTo(0.21, 10);
  });

  it.each([[undefined], [null], [{}], ["x"]])("reads %j as no usage", (entries) => {
    expect(mod.sessionTotals(entries)).toEqual({
      input: 0,
      output: 0,
      cacheRead: 0,
      cacheWrite: 0,
      cost: 0,
    });
  });

  it("ignores negative and non-numeric counts", () => {
    const totals = mod.sessionTotals([
      {
        type: "usage",
        usage: {
          input: -5,
          output: "7",
          cacheRead: Number.NaN,
          cacheWrite: 2.6,
          cost: { total: -1 },
        },
      },
    ]);
    expect(totals).toEqual({ input: 0, output: 0, cacheRead: 0, cacheWrite: 3, cost: 0 });
  });
});

describe("supportedLevels", () => {
  // pi-ai does not resolve from this repository, so these exercise the
  // written-out rule the extension falls back to.
  it.each([
    ["no model", undefined, ["off"]],
    ["a model without reasoning", { reasoning: false }, ["off"]],
    [
      "a reasoning model with no map",
      { reasoning: true },
      ["off", "minimal", "low", "medium", "high"],
    ],
    [
      "a map that names xhigh and max",
      { reasoning: true, thinkingLevelMap: { xhigh: "xhigh", max: "max" } },
      ["off", "minimal", "low", "medium", "high", "xhigh", "max"],
    ],
    [
      "a map that turns levels off with null",
      { reasoning: true, thinkingLevelMap: { minimal: null, max: null } },
      ["off", "low", "medium", "high"],
    ],
  ])("offers the right levels for %s", async (_name, model, want) => {
    expect(await mod.supportedLevels(model)).toEqual(want);
  });
});

describe("the extension inside pi", () => {
  const saved = { ...process.env };

  beforeEach(() => {
    process.env.TMUX_PANE = "%7";
    posts.length = 0;
    outcomes.length = 0;
    usageReply = enabledReply;
    fs.rmSync(policyPath, { force: true });
  });

  afterEach(() => {
    for (const k of ["TMUX_PANE", "TL_PI_MODEL", "TL_PI_THINKING"]) {
      if (saved[k] === undefined) delete process.env[k];
      else process.env[k] = saved[k];
    }
  });

  it("runs nothing when pi loads it", () => {
    const f = fakePi();
    mod.default(f.pi);
    expect(f.calls).toEqual([]);
    expect(f.handlers.size).toBeGreaterThan(0);
  });

  it("stamps done and the model details at session start", async () => {
    const f = fakePi();
    mod.default(f.pi);
    await f.fire("session_start", {}, tuiCtx());
    await settle();
    expect(stamps(f.calls)).toEqual(["done"]);
    expect(paneOption(f.calls, "@tl_pi_model")).toEqual(["anthropic/claude-sonnet-5"]);
    expect(paneOption(f.calls, "@tl_pi_thinking")).toEqual(["medium"]);
    expect(paneOption(f.calls, "@tl_pi_levels")).toEqual(["off,minimal,low,medium,high"]);
    // claude-tmux-state finds the pane from TMUX_PANE itself; tmux is told.
    for (const c of f.calls.filter((c) => c.command === "tmux")) expect(c.args).toContain("%7");
  });

  it("applies the composer's model and thinking level once, and takes them out of the environment", async () => {
    process.env.TL_PI_MODEL = "anthropic/claude-sonnet-5";
    process.env.TL_PI_THINKING = "high";
    const f = fakePi();
    mod.default(f.pi);
    await f.fire("session_start", {}, tuiCtx());
    expect(f.models).toEqual([sonnet]);
    expect(f.level()).toBe("high");
    expect(process.env.TL_PI_MODEL).toBeUndefined();
    expect(process.env.TL_PI_THINKING).toBeUndefined();
  });

  it("keeps the default model and says so when the launch model is unknown", async () => {
    process.env.TL_PI_MODEL = "openai/gone";
    const notices: string[] = [];
    const f = fakePi();
    mod.default(f.pi);
    await f.fire(
      "session_start",
      {},
      { ...tuiCtx(), ui: { notify: (m: string) => notices.push(m) } },
    );
    expect(f.models).toEqual([]);
    expect(notices.join(" ")).toContain("openai/gone");
  });

  it.each([
    ["print mode", { ...tuiCtx(), mode: "print" }, "%7"],
    ["no tmux pane", tuiCtx(), ""],
  ])("touches nothing in %s", async (_name, ctx, paneId) => {
    process.env.TMUX_PANE = paneId;
    const f = fakePi();
    mod.default(f.pi);
    await f.fire("session_start", {}, ctx);
    await f.fire("agent_start", {}, ctx);
    await f.fire("agent_settled", {}, ctx);
    await settle();
    expect(f.calls).toEqual([]);
    expect(posts).toEqual([]);
  });

  it("walks the dot through a turn in order", async () => {
    const f = fakePi();
    mod.default(f.pi);
    const ctx = tuiCtx();
    await f.fire("agent_start", {}, ctx);
    await f.fire("ui_prompt_start", {}, ctx);
    await f.fire("ui_prompt_end", {}, ctx);
    await f.fire("agent_settled", {}, ctx);
    await f.fire("ui_prompt_start", {}, ctx);
    await f.fire("ui_prompt_end", {}, ctx);
    // The last two stamps queue behind the usage post, so wait for the chain
    // rather than a fixed time.
    await vi.waitFor(() => expect(stamps(f.calls)).toHaveLength(6), { timeout: 2000 });
    expect(stamps(f.calls)).toEqual(["running", "awaiting", "running", "done", "awaiting", "done"]);
  });

  it("marks the trust question as awaiting and leaves the decision to pi", async () => {
    const f = fakePi();
    mod.default(f.pi);
    const answer = await f.fire("project_trust", {}, tuiCtx());
    await settle();
    expect(answer).toEqual({ trusted: "undecided" });
    expect(stamps(f.calls)).toEqual(["awaiting"]);
  });

  it("posts the running totals once a turn settles, and not again when nothing moved", async () => {
    const entries = [
      {
        type: "message",
        message: {
          role: "assistant",
          usage: { input: 100, output: 20, cacheRead: 0, cacheWrite: 0, cost: { total: 0.25 } },
        },
      },
    ];
    // Idle compaction off, so no idle timer asks session-events again.
    usageReply = null;
    const f = fakePi();
    mod.default(f.pi);
    const ctx = tuiCtx(entries);
    await f.fire("agent_settled", {}, ctx);
    await settle();
    await f.fire("agent_settled", {}, ctx);
    await settle();
    expect(posts).toEqual([
      {
        user: os.userInfo().username,
        tmux_session: "tl-1234",
        sessionId: "sess-1",
        model: "anthropic/claude-sonnet-5",
        costUsd: 0.25,
        tokens: { input: 100, output: 20, cacheRead: 0, cacheWrite: 0 },
      },
    ]);
    expect(paneOption(f.calls, "@tl_usage_cost")).toEqual(["0.25"]);
  });

  it("adds the org policy to every turn's system prompt, in every mode", async () => {
    fs.writeFileSync(policyPath, "  Follow the org rules.\n");
    const f = fakePi();
    mod.default(f.pi);
    const event = { systemPromptOptions: { sections: {} as Record<string, string> } };
    await f.fire("before_agent_start", event, { mode: "print" });
    expect(event.systemPromptOptions.sections).toEqual({ org_policy: "Follow the org rules." });
  });

  it("adds no section when the policy file is missing", async () => {
    const f = fakePi();
    mod.default(f.pi);
    const event = { systemPromptOptions: { sections: {} as Record<string, string> } };
    await f.fire("before_agent_start", event, tuiCtx());
    expect(event.systemPromptOptions.sections).toEqual({});
  });

  it.each([
    ["quit", ["clear"]],
    ["reload", []],
  ])("on a %s shutdown stamps %j", async (reason, want) => {
    const f = fakePi();
    mod.default(f.pi);
    await f.fire("session_shutdown", { reason }, tuiCtx());
    expect(stamps(f.calls)).toEqual(want);
  });
});

describe("idle compaction", () => {
  const saved = process.env.TMUX_PANE;
  const savedRetention = process.env.PI_CACHE_RETENTION;
  // A quiet spell long enough for the 30 ms test delay to pass, and for its
  // outcome post to land.
  const quiet = () => new Promise((resolve) => setTimeout(resolve, 250));
  const landed = (sessionId: string, n = 1) =>
    vi.waitFor(() => expect(outcomesFor(sessionId)).toHaveLength(n), { timeout: 2000 });

  beforeEach(() => {
    process.env.TMUX_PANE = "%7";
    posts.length = 0;
    outcomes.length = 0;
    usageReply = enabledReply;
  });

  afterEach(() => {
    if (saved === undefined) delete process.env.TMUX_PANE;
    else process.env.TMUX_PANE = saved;
    if (savedRetention === undefined) delete process.env.PI_CACHE_RETENTION;
    else process.env.PI_CACHE_RETENTION = savedRetention;
  });

  it("compact.when-idle-and-large compact.logs-each-run compact.silent: compacts a quiet 100k+ session once and posts the outcome", async () => {
    const f = fakePi();
    mod.default(f.pi);
    const { ctx, compact, notify } = idleCtx("large-1", 150000);
    await f.fire("agent_settled", {}, ctx);
    await landed("large-1");
    expect(compact).toHaveBeenCalledTimes(1);
    expect(outcomesFor("large-1")).toEqual([
      {
        user: os.userInfo().username,
        tmux_session: "tl-1234",
        sessionId: "large-1",
        outcome: "compacted",
        tokens: 150000,
      },
    ]);
    expect(notify).not.toHaveBeenCalled();
  });

  it("compact.when-idle-and-large: compacts at exactly the threshold", async () => {
    const f = fakePi();
    mod.default(f.pi);
    const { ctx, compact } = idleCtx("edge-1", 100000);
    await f.fire("agent_settled", {}, ctx);
    await landed("edge-1");
    expect(compact).toHaveBeenCalledTimes(1);
    expect(outcomesFor("edge-1")[0]).toMatchObject({ outcome: "compacted", tokens: 100000 });
  });

  it("compact.before-cache-expires: waits the delay session-events hands over before compacting", async () => {
    usageReply = { idleCompact: { enabled: true, minTokens: 100000, afterMs: 400 } };
    const f = fakePi();
    mod.default(f.pi);
    const { ctx, compact } = idleCtx("delay-1", 150000);
    await f.fire("agent_settled", {}, ctx);
    await settle();
    expect(compact).not.toHaveBeenCalled();
    await landed("delay-1");
    expect(compact).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["99,999 tokens", 99999, 99999],
    ["an unknown context size", null, 0],
  ])(
    "compact.skips-others compact.logs-each-run: skips %s as below-threshold",
    async (_name, tokens, logged) => {
      const id = `small-${logged}`;
      const f = fakePi();
      mod.default(f.pi);
      const { ctx, compact } = idleCtx(id, tokens);
      await f.fire("agent_settled", {}, ctx);
      await landed(id);
      expect(compact).not.toHaveBeenCalled();
      expect(outcomesFor(id)).toEqual([
        {
          user: os.userInfo().username,
          tmux_session: "tl-1234",
          sessionId: id,
          outcome: "skipped",
          tokens: logged,
          reason: "below-threshold",
        },
      ]);
    },
  );

  it.each([
    ["pi is not idle", { isIdle: () => false }],
    ["messages are queued", { hasPendingMessages: () => true }],
  ])("compact.idle-means-quiet: skips as busy when %s", async (name, override) => {
    const id = `busy-${name}`;
    const f = fakePi();
    mod.default(f.pi);
    const { ctx, compact } = idleCtx(id, 150000);
    await f.fire("agent_settled", {}, { ...ctx, ...override });
    await landed(id);
    expect(compact).not.toHaveBeenCalled();
    expect(outcomesFor(id)[0]).toMatchObject({
      outcome: "skipped",
      tokens: 150000,
      reason: "busy",
    });
  });

  it.each([
    ["a new turn", "agent_start"],
    ["typed input", "input"],
    ["an extension prompt", "ui_prompt_start"],
    ["a session switch", "session_shutdown"],
  ])("compact.idle-means-quiet: %s cancels the timer and logs nothing", async (_name, event) => {
    const id = `cancel-${event}`;
    usageReply = { idleCompact: { enabled: true, minTokens: 100000, afterMs: 100 } };
    const f = fakePi();
    mod.default(f.pi);
    const { ctx, compact } = idleCtx(id, 150000);
    await f.fire("agent_settled", {}, ctx);
    await settle();
    await f.fire(event, { reason: "reload", text: "hello" }, ctx);
    await quiet();
    expect(compact).not.toHaveBeenCalled();
    expect(outcomesFor(id)).toEqual([]);
  });

  it("compact.before-cache-expires compact.idle-means-quiet: a prompt closed outside a turn keeps the clock that started at the settle", async () => {
    // A prompt sends no model request, so the idle clock and the cache keep
    // running from the settle: the timer fires about 600 ms after it, not
    // 600 ms after the prompt closed.
    usageReply = { idleCompact: { enabled: true, minTokens: 100000, afterMs: 600 } };
    const f = fakePi();
    mod.default(f.pi);
    const { ctx, compact } = idleCtx("reprompt-1", 150000);
    await f.fire("agent_settled", {}, ctx);
    await new Promise((resolve) => setTimeout(resolve, 400));
    await f.fire("ui_prompt_start", {}, ctx);
    await f.fire("ui_prompt_end", {}, ctx);
    await new Promise((resolve) => setTimeout(resolve, 350));
    expect(compact).toHaveBeenCalledTimes(1);
    await landed("reprompt-1");
  });

  it("compact.before-cache-expires: a prompt held open past the delay does not start a late timer", async () => {
    usageReply = { idleCompact: { enabled: true, minTokens: 100000, afterMs: 100 } };
    const f = fakePi();
    mod.default(f.pi);
    const { ctx, compact } = idleCtx("reprompt-late-1", 150000);
    await f.fire("agent_settled", {}, ctx);
    await settle();
    await f.fire("ui_prompt_start", {}, ctx);
    await quiet();
    await f.fire("ui_prompt_end", {}, ctx);
    await quiet();
    expect(compact).not.toHaveBeenCalled();
    expect(outcomesFor("reprompt-late-1")).toEqual([]);
  });

  it("compact.keeps-the-message: input during a compaction goes through untouched", async () => {
    const f = fakePi();
    mod.default(f.pi);
    const { ctx, compact } = idleCtx("keep-1", 150000);
    // A compaction that has not finished yet.
    compact.mockImplementation(() => {});
    await f.fire("agent_settled", {}, ctx);
    await vi.waitFor(() => expect(compact).toHaveBeenCalledTimes(1), { timeout: 2000 });
    const answer = await f.fire("input", { text: "hello", source: "interactive" }, ctx);
    expect(answer).toBeUndefined();
  });

  it("compact.once-per-quiet-spell: compacts once until a new turn, then again", async () => {
    const f = fakePi();
    mod.default(f.pi);
    const { ctx, compact } = idleCtx("once-1", 150000);
    await f.fire("agent_settled", {}, ctx);
    await landed("once-1");
    // Still the same quiet spell: a settle without a new turn, and a prompt.
    await f.fire("agent_settled", {}, ctx);
    await f.fire("ui_prompt_start", {}, ctx);
    await f.fire("ui_prompt_end", {}, ctx);
    await quiet();
    expect(compact).toHaveBeenCalledTimes(1);
    expect(outcomesFor("once-1")).toHaveLength(1);
    // A new turn opens a new quiet spell.
    await f.fire("agent_start", {}, ctx);
    await f.fire("agent_settled", {}, ctx);
    await landed("once-1", 2);
    expect(compact).toHaveBeenCalledTimes(2);
  });

  it("compact.once-per-quiet-spell: logs a skip once per quiet spell", async () => {
    const f = fakePi();
    mod.default(f.pi);
    const { ctx } = idleCtx("skip-once-1", 5000);
    await f.fire("agent_settled", {}, ctx);
    await landed("skip-once-1");
    await f.fire("ui_prompt_start", {}, ctx);
    await f.fire("ui_prompt_end", {}, ctx);
    await quiet();
    expect(outcomesFor("skip-once-1")).toHaveLength(1);
  });

  it("compact.built-in-first: a compaction pi ran itself cancels the timer, then skips as already-compacted", async () => {
    usageReply = { idleCompact: { enabled: true, minTokens: 100000, afterMs: 100 } };
    const f = fakePi();
    mod.default(f.pi);
    const { ctx, compact } = idleCtx("builtin-1", 150000);
    await f.fire("agent_settled", {}, ctx);
    await settle();
    await f.fire("session_compact", { reason: "manual" }, ctx);
    await quiet();
    expect(compact).not.toHaveBeenCalled();
    expect(outcomesFor("builtin-1")).toEqual([]);
    // pi settles again without a new turn after its own compaction.
    await f.fire("agent_settled", {}, ctx);
    await landed("builtin-1");
    expect(compact).not.toHaveBeenCalled();
    expect(outcomesFor("builtin-1")[0]).toMatchObject({
      outcome: "skipped",
      reason: "already-compacted",
    });
  });

  it("compact.logs-each-run compact.silent: a failed compaction posts failed with the error and does not retry", async () => {
    const f = fakePi();
    mod.default(f.pi);
    const { ctx, compact, notify } = idleCtx("fail-1", 150000, "model overloaded");
    await f.fire("agent_settled", {}, ctx);
    await landed("fail-1");
    expect(outcomesFor("fail-1")[0]).toMatchObject({
      outcome: "failed",
      tokens: 150000,
      reason: "model overloaded",
    });
    await f.fire("ui_prompt_start", {}, ctx);
    await f.fire("ui_prompt_end", {}, ctx);
    await quiet();
    expect(compact).toHaveBeenCalledTimes(1);
    expect(notify).not.toHaveBeenCalled();
  });

  it.each([
    ["an older session-events that answers 204", null],
    ["a reply without the key", {}],
    ["a reply that says off", { idleCompact: { enabled: false, minTokens: 100000, afterMs: 30 } }],
    ["enabled as a string", { idleCompact: { enabled: "true", minTokens: 100000, afterMs: 30 } }],
    ["a malformed threshold", { idleCompact: { enabled: true, minTokens: "100000", afterMs: 30 } }],
    ["a zero delay", { idleCompact: { enabled: true, minTokens: 100000, afterMs: 0 } }],
    [
      "a delay past the timer limit",
      { idleCompact: { enabled: true, minTokens: 100000, afterMs: 2 ** 31 } },
    ],
  ])("compact.off-switch: %s means no timer and no post", async (name, reply) => {
    const id = `off-${name}`;
    usageReply = reply;
    const f = fakePi();
    mod.default(f.pi);
    const { ctx, compact } = idleCtx(id, 150000);
    await f.fire("agent_settled", {}, ctx);
    await quiet();
    expect(posts).toHaveLength(1);
    expect(compact).not.toHaveBeenCalled();
    expect(outcomesFor(id)).toEqual([]);
  });

  it("compact.off-switch: a later reply that says off stops the next timer", async () => {
    const f = fakePi();
    mod.default(f.pi);
    const first = idleCtx("switch-1", 150000);
    await f.fire("agent_settled", {}, first.ctx);
    await landed("switch-1");
    usageReply = { idleCompact: { enabled: false, minTokens: 100000, afterMs: 30 } };
    await f.fire("agent_start", {}, first.ctx);
    // New totals, so the settle posts and reads the new reply.
    const second = idleCtx("switch-1-again", 150000);
    await f.fire("agent_settled", {}, second.ctx);
    await quiet();
    expect(second.compact).not.toHaveBeenCalled();
    expect(outcomesFor("switch-1-again")).toEqual([]);
  });

  it.each([
    [
      "the switch is turned off",
      { idleCompact: { enabled: false, minTokens: 100000, afterMs: 200 } },
    ],
    ["session-events answers 204", null],
  ])(
    "compact.off-switch: an armed timer asks session-events again and stops when %s",
    async (name, reply) => {
      const id = `armed-off-${name}`;
      usageReply = { idleCompact: { enabled: true, minTokens: 100000, afterMs: 200 } };
      const f = fakePi();
      mod.default(f.pi);
      const { ctx, compact } = idleCtx(id, 150000);
      await f.fire("agent_settled", {}, ctx);
      await settle();
      expect(posts).toHaveLength(1);
      // The operator turns the feature off while the timer runs; no turn
      // follows, so no ordinary usage post brings the news.
      usageReply = reply;
      await quiet();
      expect(posts).toHaveLength(2);
      // Unchanged totals go out marked settingOnly: session-events answers
      // with the setting and records no reading, so the spend row's last
      // activity stays at the settle.
      expect(posts[1]).toEqual({ ...posts[0], settingOnly: true });
      expect(compact).not.toHaveBeenCalled();
      expect(outcomesFor(id)).toEqual([]);
    },
  );

  it("compact.when-idle-and-large: the fire uses the threshold session-events gives at that moment", async () => {
    usageReply = { idleCompact: { enabled: true, minTokens: 100000, afterMs: 200 } };
    const f = fakePi();
    mod.default(f.pi);
    const { ctx, compact } = idleCtx("armed-threshold-1", 150000);
    await f.fire("agent_settled", {}, ctx);
    await settle();
    usageReply = { idleCompact: { enabled: true, minTokens: 200000, afterMs: 200 } };
    await landed("armed-threshold-1");
    expect(compact).not.toHaveBeenCalled();
    expect(outcomesFor("armed-threshold-1")[0]).toMatchObject({
      outcome: "skipped",
      reason: "below-threshold",
    });
  });

  it.each([
    ["pi on its default 5-minute cache", undefined],
    ["pi on the short cache", "short"],
    ["pi on the 1-hour cache", "long"],
  ])(
    "compact.uncached-any-ttl: compacts %s, because pi's summary request never reads the prompt cache",
    async (name, retention) => {
      const id = `any-ttl-${name}`;
      if (retention === undefined) delete process.env.PI_CACHE_RETENTION;
      else process.env.PI_CACHE_RETENTION = retention;
      const f = fakePi();
      mod.default(f.pi);
      const { ctx, compact } = idleCtx(id, 150000);
      await f.fire("agent_settled", {}, ctx);
      await landed(id);
      expect(compact).toHaveBeenCalledTimes(1);
      expect(outcomesFor(id)).toMatchObject([{ outcome: "compacted", tokens: 150000 }]);
    },
  );

  // pi reports the session idle while a pi-subagents background run goes on.
  // pi-subagents announces each run on pi's event bus when it starts and when
  // its result is delivered, keyed by the session file (or the session id
  // when there is none).
  const started = (runId: string, sessionId: string) => ({
    id: runId,
    sessionId: `/sessions/${sessionId}.jsonl`,
  });

  it("compact.idle-means-quiet: skips as busy while a pi-subagents background run goes on", async () => {
    const id = "bg-running-1";
    const f = fakePi();
    mod.default(f.pi);
    const { ctx, compact } = idleCtx(id, 150000);
    f.emit("subagent:async-started", started("run-bg-1", id));
    await f.fire("agent_settled", {}, ctx);
    await landed(id);
    expect(compact).not.toHaveBeenCalled();
    expect(outcomesFor(id)[0]).toMatchObject({
      outcome: "skipped",
      tokens: 150000,
      reason: "busy",
    });
  });

  it("compact.idle-means-quiet: compacts once the background run has ended", async () => {
    const id = "bg-ended-1";
    const f = fakePi();
    mod.default(f.pi);
    const { ctx, compact } = idleCtx(id, 150000);
    f.emit("subagent:async-started", started("run-bg-2", id));
    f.emit("subagent:async-complete", { runId: "run-bg-2", sessionId: started("", id).sessionId });
    await f.fire("agent_settled", {}, ctx);
    await landed(id);
    expect(compact).toHaveBeenCalledTimes(1);
  });

  it("compact.idle-means-quiet: a background run of another session does not hold this one", async () => {
    const id = "bg-other-1";
    const f = fakePi();
    mod.default(f.pi);
    const { ctx, compact } = idleCtx(id, 150000);
    f.emit("subagent:async-started", started("run-bg-3", "some-earlier-session"));
    await f.fire("agent_settled", {}, ctx);
    await landed(id);
    expect(compact).toHaveBeenCalledTimes(1);
  });

  it("compact.idle-means-quiet: a background run started before a /reload still holds the session", async () => {
    const id = "bg-reload-1";
    const f = fakePi();
    mod.default(f.pi);
    f.emit("subagent:async-started", started("run-bg-4", id));
    // pi builds a new runtime and loads the module afresh.
    vi.resetModules();
    const reloaded: Mod = await import("../../devvm/pi-extension.js");
    const g = fakePi();
    reloaded.default(g.pi);
    const { ctx, compact } = idleCtx(id, 150000);
    await g.fire("agent_settled", {}, ctx);
    await landed(id);
    expect(compact).not.toHaveBeenCalled();
    expect(outcomesFor(id)[0]).toMatchObject({ outcome: "skipped", reason: "busy" });
    // Its end, announced on the new runtime's bus, frees the next quiet spell.
    g.emit("subagent:async-complete", { runId: "run-bg-4" });
    await g.fire("agent_start", {}, ctx);
    await g.fire("agent_settled", {}, ctx);
    await landed(id, 2);
    expect(compact).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["a threshold compaction", "threshold"],
    ["an overflow compaction", "overflow"],
  ])(
    "compact.when-idle-and-large: %s inside a turn does not stop the idle compaction after it",
    async (_name, reason) => {
      const id = `in-turn-${reason}`;
      const f = fakePi();
      mod.default(f.pi);
      const { ctx, compact } = idleCtx(id, 150000);
      await f.fire("agent_start", {}, ctx);
      await f.fire("session_compact", { reason, willRetry: reason === "overflow" }, ctx);
      await f.fire("agent_settled", {}, ctx);
      await landed(id);
      expect(compact).toHaveBeenCalledTimes(1);
      expect(outcomesFor(id)[0]).toMatchObject({ outcome: "compacted", tokens: 150000 });
    },
  );

  it.each([
    ["print mode", "%7", "print"],
    ["no tmux pane", "", "tui"],
  ])("compact.skips-others: never arms in %s", async (name, paneId, mode) => {
    const id = `other-${name}`;
    process.env.TMUX_PANE = paneId;
    const f = fakePi();
    mod.default(f.pi);
    const { ctx, compact } = idleCtx(id, 150000);
    await f.fire("agent_settled", {}, { ...ctx, mode });
    await quiet();
    expect(compact).not.toHaveBeenCalled();
    expect(outcomes).toEqual([]);
  });
});
