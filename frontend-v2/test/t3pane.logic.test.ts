/**
 * What the T3 pane shows for the selection (specs/002-t3-mode): the owner's
 * own T3 host only, a selected thread that left the list as gone, and nothing
 * at all for a tmux session, which must never reach a terminal mount under a
 * `t3_` name because attaching to a name creates a tmux session of it.
 */
import { describe, it, expect } from "vitest";
import {
  isT3Selection,
  T3_FRAME_ALLOW,
  t3OpenFailure,
  t3PaneTarget,
  tmuxMounts,
  type T3PaneInput,
} from "../src/components/t3pane.logic";
import { EMPTY_KEEP, keepSelected } from "../src/store/keepalive";
import type { Session } from "../src/types/lobby";

const ALIAS = "t3_abcdefghijkl";
const URL = "https://t3-wizard.example.test/env/mcp%3A1";

const row = (over: Partial<Session> = {}): Session => ({
  name: ALIAS,
  title: "Fix the login page",
  attached: 0,
  lastActivity: 0,
  created: 0,
  tool: "claude",
  owner: "wizard",
  origin: "user",
  backend: "t3",
  url: URL,
  appUrl: "t3code://threads/env/mcp:1",
  t3: { url: URL, stale: false },
  ...over,
});

const tmux = (name: string, over: Partial<Session> = {}): Session => ({
  name,
  attached: 0,
  lastActivity: 0,
  created: 0,
  tool: "claude",
  owner: "wizard",
  ...over,
});

const input = (over: Partial<T3PaneInput> = {}): T3PaneInput => ({
  sel: { name: ALIAS },
  sessions: [row()],
  me: "wizard",
  pending: new Map(),
  lens: "",
  ...over,
});

describe("t3PaneTarget", () => {
  it("mode.deep-link: frames the row's own t3.url", () => {
    expect(t3PaneTarget(input())).toMatchObject({
      kind: "thread",
      alias: ALIAS,
      title: "Fix the login page",
      frameUrl: URL,
      openUrl: URL,
      appUrl: "t3code://threads/env/mcp:1",
      stale: false,
    });
  });

  it("mode.owner-only: a foreign T3 row has no frameUrl, and names its owner", () => {
    const t = t3PaneTarget(
      input({
        sel: { name: ALIAS, owner: "emo" },
        sessions: [row({ owner: "emo", t3: { url: "https://t3-emo.example.test/e/t" } })],
      }),
    );
    expect(t).toMatchObject({ kind: "thread", owner: "emo" });
    expect(t?.kind === "thread" && t.frameUrl).toBeFalsy();
  });

  it("mode.owner-only: an own row with no t3.url has no frameUrl, and still opens elsewhere", () => {
    const t = t3PaneTarget(input({ sessions: [row({ t3: undefined })] }));
    expect(t).toMatchObject({ kind: "thread", openUrl: URL });
    expect(t?.kind === "thread" && t.frameUrl).toBeFalsy();
  });

  it("mode.owner-only: the frame reads t3.url only, never the row's plain url", () => {
    const t = t3PaneTarget(input({ sessions: [row({ t3: { stale: false } })] }));
    expect(t?.kind === "thread" && t.frameUrl).toBeFalsy();
  });

  it("mode.admin-act-as: in a lens on emo, emo's own row frames", () => {
    const emoUrl = "https://t3-emo.example.test/env/t";
    const t = t3PaneTarget(
      input({
        me: "emo",
        lens: "emo",
        sessions: [row({ owner: "emo", url: emoUrl, t3: { url: emoUrl } })],
      }),
    );
    expect(t).toMatchObject({ kind: "thread", frameUrl: emoUrl, shareable: false });
  });

  it("share.t3-links: an own row is shareable outside a lens", () => {
    expect(t3PaneTarget(input())).toMatchObject({ shareable: true });
  });

  it("mode.unreachable: carries the row's stale mark", () => {
    const t = t3PaneTarget(input({ sessions: [row({ t3: { url: URL, stale: true } })] }));
    expect(t).toMatchObject({ kind: "thread", stale: true });
  });

  it("mode.t3-for-t3-rows-only: a tmux selection returns null", () => {
    expect(t3PaneTarget(input({ sel: { name: "work" }, sessions: [row(), tmux("work")] }))).toBe(
      null,
    );
    expect(t3PaneTarget(input({ sel: null }))).toBe(null);
  });

  it("mode.t3-for-t3-rows-only: a selected t3_ alias that left the list is gone", () => {
    expect(t3PaneTarget(input({ sessions: [tmux("work")] }))).toEqual({
      kind: "gone",
      alias: ALIAS,
      title: ALIAS,
    });
  });

  it("mode.in-pane: a created thread frames from the pending map before a poll lists it", () => {
    const pending = new Map([
      ["t3_newnewnewnew", { url: "https://x/y", appUrl: "t3code://y", title: "hi" }],
    ]);
    expect(
      t3PaneTarget(input({ sel: { name: "t3_newnewnewnew" }, sessions: [], pending })),
    ).toMatchObject({
      kind: "thread",
      alias: "t3_newnewnewnew",
      title: "hi",
      frameUrl: "https://x/y",
      appUrl: "t3code://y",
      stale: false,
    });
  });
});

describe("the keepalive guard", () => {
  const sessions = [row(), tmux("work"), tmux("deploy")];
  const isT3 = (s: { name: string; owner?: string }) =>
    isT3Selection({ ...input({ sessions }), sel: s });

  it("mode.t3-for-t3-rows-only: a T3 selection mounts no terminal slot", () => {
    const keep = tmuxMounts({ name: ALIAS }, [], isT3);
    expect(keep).toEqual([]);
    const state = keep.reduce((s, sel) => keepSelected(s, sel, 1), EMPTY_KEEP);
    expect(state.list).toEqual([]);
  });

  it("mode.t3-for-t3-rows-only: T3 workspace members are skipped, tmux ones kept", () => {
    const keep = tmuxMounts({ name: "work" }, [{ name: ALIAS }, { name: "deploy" }], isT3);
    expect(keep.map((s) => s.name)).toEqual(["work", "deploy"]);
  });

  it("mode.t3-for-t3-rows-only: a pending T3 create and a gone alias are T3 too", () => {
    const pending = new Map([["t3_newnewnewnew", { url: "u", appUrl: "" }]]);
    expect(isT3Selection(input({ sel: { name: "t3_newnewnewnew" }, sessions: [], pending }))).toBe(
      true,
    );
    expect(isT3Selection(input({ sel: { name: "t3_zzzzzzzzzzzz" }, sessions: [] }))).toBe(true);
    expect(isT3Selection(input({ sel: { name: "work" }, sessions }))).toBe(false);
  });
});

describe("t3OpenFailure", () => {
  const ok = { missingUrl: false, errored: false, timedOut: false };

  it("observe.t3-open-failures: maps each failure to its cause", () => {
    expect(t3OpenFailure(ok)).toBe(null);
    expect(t3OpenFailure({ ...ok, timedOut: true })).toBe("timeout");
    expect(t3OpenFailure({ ...ok, errored: true })).toBe("error");
    expect(t3OpenFailure({ ...ok, missingUrl: true })).toBe("error");
  });

  it("observe.t3-open-failures: only the frame's own failures count", () => {
    // A stale row is a failed MCP poll; the frame's load or error decides.
    expect(t3OpenFailure(ok)).toBe(null);
    expect(t3OpenFailure({ ...ok, timedOut: true })).toBe("timeout");
    expect(t3OpenFailure({ ...ok, errored: true })).toBe("error");
  });
});

describe("T3_FRAME_ALLOW", () => {
  const items = () => T3_FRAME_ALLOW.split(";").map((i) => i.trim().split(/\s+/));
  const CONTRACT = [
    "microphone",
    "camera",
    "display-capture",
    "clipboard-read",
    "clipboard-write",
    "fullscreen",
    "publickey-credentials-get",
    "publickey-credentials-create",
    "geolocation",
  ];

  it("mode.frame-permissions: every feature of the contract, for the T3 host only", () => {
    // No origin list means the src's origin alone. A `*` would hand a grant the
    // person gave the lobby to any page the frame is later moved to.
    expect(items().map(([f]) => f)).toEqual(CONTRACT);
    for (const [feature, ...origins] of items()) {
      expect(origins).not.toContain("*");
      if (feature !== "publickey-credentials-get") expect(origins).toEqual([]);
    }
  });

  it("mode.sign-in-in-pane: passkeys also reach Authentik, where a lapsed sign-in lands", () => {
    const get = items().find(([f]) => f === "publickey-credentials-get")!;
    expect(get.slice(1)).toEqual(["'src'", "https://authentik.viktorbarzin.me"]);
  });
});
