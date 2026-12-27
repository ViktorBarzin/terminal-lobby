/**
 * Prompt source in the Text view (specs/004-prompt-source): sessionio marks a
 * prompt's user event `source` "text-view" or "terminal", and with the roamed
 * `textView.showPromptSource` on, the bubble's border takes its colour.
 */
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, render } from "@solidjs/testing-library";
import { createSignal } from "solid-js";
import { parseEvent, type Event } from "../src/types/events";
import { deriveRows, type UserRow } from "../src/components/timeline.logic";
import { MessagesTimeline } from "../src/components/MessagesTimeline";
import {
  applyPatch,
  changedPrefPaths,
  coercePrefs,
  composeDoc,
  createPrefsStore,
  mergeAdopt,
  PREF_DEFAULTS,
} from "../src/store/prefs";
import { AppearancePage } from "../src/components/settings/pages/AppearancePage";

beforeEach(() => localStorage.clear());
afterEach(cleanup);

const ev = (e: Partial<Event> & Pick<Event, "id" | "kind">): Event => ({ session: "s", ...e });
const wire = (source: unknown): string =>
  JSON.stringify({ id: 1, kind: "user", session: "s", body: "hi", source });

describe("the event's source", () => {
  it.each(["text-view", "terminal"] as const)("source.from-history: keeps %s", (s) => {
    expect(parseEvent(wire(s))?.source).toBe(s);
  });

  it.each([["composer"], ["human"], [""], [3], [null]])(
    "source.none-otherwise: reads %j as no source",
    (s) => {
      const e = parseEvent(wire(s));
      expect(e).not.toBeNull();
      expect(e).not.toHaveProperty("source");
    },
  );

  it("source.text-view: the user row carries it", () => {
    const rows = deriveRows([ev({ id: 1, kind: "user", body: "hi", source: "text-view" })]);
    const user = rows.find((r): r is UserRow => r.kind === "user");
    expect(user?.source).toBe("text-view");
  });

  it("source.none-otherwise: a row whose event has none carries none", () => {
    const rows = deriveRows([ev({ id: 1, kind: "user", body: "hi" })]);
    const user = rows.find((r): r is UserRow => r.kind === "user");
    expect(user).toBeDefined();
    expect(user).not.toHaveProperty("source");
  });
});

describe("the border", () => {
  const bubble = (c: HTMLElement) => c.querySelector<HTMLElement>(".tl-bubble-user")!;

  it.each([
    ["text-view", "Sent from the Text view"],
    ["terminal", "Typed in the Terminal"],
  ] as const)("border.colours border.tooltip: %s reads %j", (source, words) => {
    const { container } = render(() => (
      <MessagesTimeline
        events={[ev({ id: 1, kind: "user", body: "hi", source })]}
        showPromptSource
      />
    ));
    const b = bubble(container);
    expect(b.dataset.source).toBe(source);
    expect(b.title).toBe(words);
    expect(b.querySelector(".tl-sr-only")?.textContent).toBe(words);
  });

  it("setting.off-by-default: nothing changes while the setting is off", () => {
    const { container } = render(() => (
      <MessagesTimeline events={[ev({ id: 1, kind: "user", body: "hi", source: "terminal" })]} />
    ));
    const b = bubble(container);
    expect(b.hasAttribute("data-source")).toBe(false);
    expect(b.hasAttribute("title")).toBe(false);
    expect(b.querySelector(".tl-sr-only")).toBeNull();
  });

  it("border.colours: a prompt with no source keeps its plain bubble", () => {
    const { container } = render(() => (
      <MessagesTimeline events={[ev({ id: 1, kind: "user", body: "hi" })]} showPromptSource />
    ));
    expect(bubble(container).hasAttribute("data-source")).toBe(false);
    expect(bubble(container).querySelector(".tl-sr-only")).toBeNull();
  });

  it("border.not-on-queued: a sending row and a queued ghost have no source border", () => {
    const { container } = render(() => (
      <MessagesTimeline
        events={[
          ev({ id: 1, kind: "user", turnId: "t1", body: "first", source: "terminal" }),
          ev({ id: 2, kind: "text", turnId: "t1", body: "working" }),
          ev({ id: 3, kind: "user", turnId: "t2", body: "second", sending: true }),
        ]}
        queued={["later"]}
        showPromptSource
      />
    ));
    expect(container.querySelectorAll(".tl-bubble-user[data-source]")).toHaveLength(1);
    expect(container.querySelector(".tl-bubble-ghost[data-source]")).toBeNull();
  });

  it("setting.live: turning the setting off removes the border without a reload", () => {
    const [on, setOn] = createSignal(true);
    const { container } = render(() => (
      <MessagesTimeline
        events={[ev({ id: 1, kind: "user", body: "hi", source: "terminal" })]}
        showPromptSource={on()}
      />
    ));
    expect(bubble(container).dataset.source).toBe("terminal");
    setOn(false);
    expect(bubble(container).hasAttribute("data-source")).toBe(false);
  });
});

describe("textView.showPromptSource", () => {
  it("setting.off-by-default: is off unless the doc holds true", () => {
    expect(PREF_DEFAULTS.textView.showPromptSource).toBe(false);
    expect(coercePrefs({}).textView.showPromptSource).toBe(false);
    expect(coercePrefs({ textView: { showPromptSource: "true" } }).textView.showPromptSource).toBe(
      false,
    );
    expect(coercePrefs({ textView: { showPromptSource: true } }).textView.showPromptSource).toBe(
      true,
    );
  });

  it("setting.roams: is written to the doc, beside keys this build does not know", () => {
    const doc = composeDoc(
      { textView: { later: 1 } },
      applyPatch(PREF_DEFAULTS, { textView: { showPromptSource: true } }),
    );
    expect(doc.textView).toEqual({ later: 1, showPromptSource: true });
    const merged = mergeAdopt({ textView: { later: 1 } }, { textView: { showPromptSource: true } });
    expect(merged.textView).toEqual({ later: 1, showPromptSource: true });
  });

  it("setting.roams: a change is reported by its path", () => {
    const next = applyPatch(PREF_DEFAULTS, { textView: { showPromptSource: true } });
    expect(changedPrefPaths(PREF_DEFAULTS, next)).toEqual([["textView.showPromptSource", "true"]]);
  });
});

describe("Settings > Appearance", () => {
  it("setting.everyone setting.key: a toggle turns it on and says what the colours mean", () => {
    const prefs = createPrefsStore({
      fetchImpl: async () => new Response("{}", { status: 200 }),
    });
    const { container, getByRole } = render(() => <AppearancePage prefs={prefs} />);
    fireEvent.click(getByRole("button", { name: "Explain Show where each prompt was sent from" }));
    expect(container.textContent).toContain(
      "Blue: sent from the Text view. Amber: typed in the Terminal.",
    );
    const toggle = getByRole("switch", { name: "Show where each prompt was sent from" });
    fireEvent.click(toggle);
    expect(prefs.prefs().textView.showPromptSource).toBe(true);
  });
});

describe("the stylesheet", () => {
  const css = readFileSync(resolve(process.cwd(), "src/app.css"), "utf8").replace(
    /\/\*[\s\S]*?\*\//g,
    "",
  );
  const rule = (selector: string): string => {
    const at = css.indexOf(`${selector} {`);
    expect(at).toBeGreaterThan(-1);
    return css.slice(at, css.indexOf("}", at));
  };

  it("border.keeps-person-tint: the source border takes the person ring's place and leaves the tint", () => {
    const source = rule(".tl-bubble-user[data-source]");
    expect(source).toContain("var(--tl-source)");
    expect(source).not.toContain("background");
    expect(css.indexOf(".tl-bubble-user[data-source] {")).toBeGreaterThan(
      css.indexOf(".tl-bubble-user[data-who] {"),
    );
  });

  it("border.colours: blue for the Text view, amber for the Terminal, from the theme", () => {
    expect(rule('.tl-bubble-user[data-source="text-view"]')).toContain("--terminal-ansi-blue");
    expect(rule('.tl-bubble-user[data-source="terminal"]')).toContain("--terminal-ansi-yellow");
  });
});

describe("an admin acting as someone", () => {
  type Call = { url: string; method: string; body?: unknown };
  const fakeServer = (own: Record<string, unknown>, target: Record<string, unknown>) => {
    const calls: Call[] = [];
    const fetchImpl = async (url: string, init?: RequestInit) => {
      const method = init?.method ?? "GET";
      const body = typeof init?.body === "string" ? JSON.parse(init.body) : undefined;
      calls.push({ url, method, body });
      if (method === "PUT") return new Response(null, { status: 204 });
      return new Response(JSON.stringify(url.includes("as=emo") ? target : own), { status: 200 });
    };
    return { calls, fetchImpl };
  };

  it("setting.viewer-own: reads the admin's own setting, not the account they act as", async () => {
    const srv = fakeServer({ textView: { showPromptSource: true } }, { fontSize: 15 });
    const prefs = createPrefsStore({ fetchImpl: srv.fetchImpl, actAs: "emo", putDebounceMs: 0 });
    await prefs.bootSync();
    expect(prefs.promptSource()).toBe(true);
    expect(srv.calls.some((c) => c.method === "GET" && !c.url.includes("as="))).toBe(true);
  });

  it("setting.viewer-own: turning it on writes the admin's own doc and never the other account's", async () => {
    const srv = fakeServer({ fontSize: 13, textView: { later: 1 } }, { fontSize: 15 });
    const prefs = createPrefsStore({ fetchImpl: srv.fetchImpl, actAs: "emo", putDebounceMs: 0 });
    await prefs.bootSync();
    await prefs.setPromptSource(true);
    await new Promise((r) => setTimeout(r, 5));
    const puts = srv.calls.filter((c) => c.method === "PUT");
    expect(puts.filter((c) => c.url.includes("as=emo"))).toEqual([]);
    expect(puts).toEqual([
      {
        url: expect.not.stringContaining("as="),
        method: "PUT",
        body: { fontSize: 13, textView: { later: 1, showPromptSource: true } },
      },
    ]);
    expect(prefs.promptSource()).toBe(true);
  });

  it("setting.viewer-own: on your own account it is the roamed pref", () => {
    const prefs = createPrefsStore({ fetchImpl: async () => new Response("{}", { status: 200 }) });
    expect(prefs.promptSource()).toBe(false);
    void prefs.setPromptSource(true);
    expect(prefs.prefs().textView.showPromptSource).toBe(true);
    expect(prefs.promptSource()).toBe(true);
  });
});
