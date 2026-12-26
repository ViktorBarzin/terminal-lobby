/**
 * Reasoning first (Viktor, 2026-12-12: "emo cares only about the reasoning
 * parts, not the commands"). A work group reads as Claude's thoughts in full,
 * with each run of calls between them folded to one quiet line, "Ran 2
 * commands", that opens to the calls.
 */
import { describe, it, expect, afterEach } from "vitest";
import { render, cleanup, fireEvent } from "@solidjs/testing-library";
import type { Event } from "../src/types/events";
import { ThinkingRowView, WorkGroupRowView } from "../src/components/rows";
import {
  deriveRows,
  stepSegments,
  type ThinkingRow,
  type WorkGroupRow,
} from "../src/components/timeline.logic";

afterEach(cleanup);

const ev = (e: Partial<Event> & Pick<Event, "id" | "kind">): Event => ({ session: "s", ...e });
const bash = (id: number, toolId: string, command: string): Event =>
  ev({ id, kind: "tool_use", tool: "Bash", toolId, body: JSON.stringify({ command }) });
const read = (id: number, toolId: string, path: string): Event =>
  ev({ id, kind: "tool_use", tool: "Read", toolId, body: JSON.stringify({ file_path: path }) });
const result = (id: number, toolId: string, body: string, more: Partial<Event> = {}): Event =>
  ev({ id, kind: "tool_result", toolId, body, ...more });

function groupOf(events: Event[]): WorkGroupRow {
  const g = deriveRows(events)
    .flatMap((r) => (r.kind === "turn-fold" ? r.hidden : [r]))
    .find((r): r is WorkGroupRow => r.kind === "work-group");
  if (!g) throw new Error("no work group derived");
  return g;
}

const THOUGHT =
  "I'm checking whether the router saved its config before the reboot.\n\nThe log shows **two** restarts, so I'll compare their times.";

/** A running turn: a thought, two calls, a second thought, a call in flight. */
const TURN: Event[] = [
  ev({ id: 1, kind: "user", body: "why did it reboot?" }),
  ev({ id: 2, kind: "thinking", body: THOUGHT }),
  bash(3, "b1", "journalctl -b -1 | tail"),
  result(4, "b1", "restart"),
  read(5, "r1", "/etc/router.conf"),
  result(6, "r1", "saved=1"),
  ev({ id: 7, kind: "thinking", body: "The second restart came from the update job." }),
  bash(8, "b2", "systemctl status updater"),
];

function mount(row: WorkGroupRow) {
  const { container } = render(() => <WorkGroupRowView row={row} session="s" me="wizard" />);
  const runs = () => [...container.querySelectorAll<HTMLElement>(".tl-step-run")];
  const thoughts = () => [...container.querySelectorAll<HTMLElement>(".tl-step-thought")];
  return { container, runs, thoughts };
}

describe("stepSegments", () => {
  it("splits a group's calls into thoughts and the runs of calls between them", () => {
    const segs = stepSegments(groupOf(TURN).calls);
    expect(segs.map((s) => (s.kind === "thought" ? "thought" : `calls:${s.calls.length}`))).toEqual(
      ["thought", "calls:2", "thought", "calls:1"],
    );
  });
});

describe("<WorkGroupRowView> reasoning first", () => {
  it("shows each thought in full, as prose, with nothing to press", () => {
    const { thoughts } = mount(groupOf(TURN));
    expect(thoughts()).toHaveLength(2);
    expect(thoughts()[0]!.querySelectorAll("p")).toHaveLength(2);
    expect(thoughts()[0]!.querySelector("strong")?.textContent).toBe("two");
    expect(thoughts()[0]!.querySelector("button")).toBeNull();
    expect(thoughts()[1]!.textContent).toContain("came from the update job");
  });

  it("folds each run of calls to one quiet line that says what it did", () => {
    const { container, runs } = mount(groupOf(TURN));
    expect(runs().map((r) => r.querySelector(".tl-run-sum")?.textContent)).toEqual([
      "Ran 1 command, read 1 file",
      "Running systemctl status updater…",
    ]);
    expect(container.querySelector(".tl-group-call")).toBeNull();
    expect(container.textContent).not.toContain("journalctl");
  });

  it("opens a run to its calls, each opening to its output", () => {
    const { runs } = mount(groupOf(TURN));
    const btn = runs()[0]!.querySelector<HTMLButtonElement>(".tl-run-btn")!;
    expect(btn.getAttribute("aria-expanded")).toBe("false");
    fireEvent.click(btn);
    expect(btn.getAttribute("aria-expanded")).toBe("true");
    const calls = runs()[0]!.querySelectorAll<HTMLElement>(".tl-group-call");
    expect([...calls].map((c) => c.querySelector(".tl-group-call-label")?.textContent)).toEqual([
      "journalctl -b -1 | tail",
      "/etc/router.conf",
    ]);
    fireEvent.click(calls[0]!.querySelector(".tl-group-call-head")!);
    expect(calls[0]!.textContent).toContain("restart");
  });

  it("spins on the run whose call is still out, and only on it", () => {
    const { runs } = mount(groupOf(TURN));
    expect(runs()[0]!.getAttribute("data-status")).toBe("ok");
    expect(runs()[0]!.querySelector(".tl-group-spin")).toBeNull();
    expect(runs()[1]!.getAttribute("data-status")).toBe("running");
    expect(runs()[1]!.querySelector(".tl-group-spin")).not.toBeNull();
  });

  // Seen live on 2026-12-12: the run with a command in flight read "Ran 1
  // command" beside its spinner, as if the command were done.
  it("says what is running now, after what the run already did", () => {
    const { runs } = mount(
      groupOf([
        ev({ id: 1, kind: "user", body: "go" }),
        bash(2, "b1", "ls"),
        result(3, "b1", "a"),
        bash(4, "b2", "pwd"),
        result(5, "b2", "/"),
        read(6, "r1", "/etc/hosts"),
      ]),
    );
    expect(runs()[0]!.querySelector(".tl-run-sum")?.textContent).toBe(
      "Ran 2 commands · Reading /etc/hosts…",
    );
  });

  // Emo's switch records, 2026-12-15: three times in one day he left a line
  // reading only "Running…" or "Searching…" for the Terminal, which names the
  // command or the query, and did nothing there but look.
  it("names the call in flight, as the Terminal does", () => {
    const { runs } = mount(
      groupOf([
        ev({ id: 1, kind: "user", body: "go" }),
        ev({
          id: 2,
          kind: "tool_use",
          tool: "WebSearch",
          toolId: "w1",
          body: JSON.stringify({ query: "public finance act" }),
        }),
      ]),
    );
    expect(runs()[0]!.querySelector(".tl-run-sum")?.textContent).toBe(
      "Searching public finance act…",
    );
  });

  it("names a command in flight by its one-line label, with one ellipsis", () => {
    const { runs } = mount(
      groupOf([
        ev({ id: 1, kind: "user", body: "go" }),
        bash(2, "b1", "cd /tmp && cat > a.py <<'EOF'\nprint(1)\nEOF"),
      ]),
    );
    expect(runs()[0]!.querySelector(".tl-run-sum")?.textContent).toBe(
      "Running cat > a.py <<'EOF' …",
    );
  });

  // Emo's switch records: on 2026-12-16 the line read "Running python3 - <<'EOF' …"
  // while the Terminal titled the same call "Fetching video surveillance
  // dashboard config", from the command's description. On 2026-12-26 it read
  // "Ran 1 command · Read the latest messages…" for a command 80 s into its
  // run, which the Terminal titled "Reading the latest messages". He looked
  // and left both times.
  it("names a command in flight by its description when it has one", () => {
    const { runs } = mount(
      groupOf([
        ev({ id: 1, kind: "user", body: "go" }),
        bash(2, "b1", "ls /"),
        result(3, "b1", "bin"),
        ev({
          id: 4,
          kind: "tool_use",
          tool: "Bash",
          toolId: "b2",
          body: JSON.stringify({
            command: "cd /tmp && python3 - <<'EOF'\nprint(1)\nEOF",
            description: "Fetch dashboard config",
          }),
        }),
      ]),
    );
    expect(runs()[0]!.querySelector(".tl-run-sum")?.textContent).toBe(
      "Ran 1 command · Fetching dashboard config…",
    );
  });

  it("says on the run's line that a call in it failed", () => {
    const { runs } = mount(
      groupOf([
        ev({ id: 1, kind: "user", body: "go" }),
        bash(2, "b1", "false"),
        result(3, "b1", "exit 1", { isError: true }),
        ev({ id: 4, kind: "text", body: "It failed." }),
      ]),
    );
    expect(runs()[0]!.getAttribute("data-status")).toBe("error");
    expect(runs()[0]!.querySelector(".tl-run-st")?.textContent).toContain("1 failed");
  });

  it("says Thinking with a spinner while a thought has no words yet", () => {
    const { thoughts } = mount(
      groupOf([
        ev({ id: 1, kind: "user", body: "go" }),
        bash(2, "b1", "ls"),
        result(3, "b1", "a"),
        ev({ id: -7, kind: "thinking", body: "", streaming: true }),
      ]),
    );
    expect(thoughts()).toHaveLength(1);
    expect(thoughts()[0]!.textContent).toContain("Thinking");
    expect(thoughts()[0]!.querySelector(".tl-group-spin")).not.toBeNull();
  });
});

describe("<ThinkingRowView> reasoning first", () => {
  it("shows a lone thought in full, with nothing to press", () => {
    const row: ThinkingRow = { kind: "thinking", key: "t", id: 9, body: THOUGHT, turnKey: "u" };
    const { container } = render(() => <ThinkingRowView row={row} />);
    expect(container.querySelectorAll(".tl-step-thought p")).toHaveLength(2);
    expect(container.querySelector("button")).toBeNull();
  });
});
