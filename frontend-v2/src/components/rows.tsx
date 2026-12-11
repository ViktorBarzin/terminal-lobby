import {
  createMemo,
  createSignal,
  For,
  Index,
  Match,
  onCleanup,
  Show,
  Switch,
  type Component,
} from "solid-js";
import { Markdown } from "./Markdown";
import { Picture } from "./Attachment";
import { contentUrlFor } from "../lib/attachments";
import { toolImageUrl, withOwner } from "../lib/config";
import { useSessionOwner } from "../lib/session-owner";
import type { PictureKind } from "../store/picture";
import { commandOutput, diffHunks, diffStat, type ItemType } from "./canonicalize";
import {
  declinedCall,
  stoppedCall,
  groupSummary,
  planHeader,
  planSummary,
  shortTarget,
  liveCall,
  type LiveCall,
  shownPlanOutcome,
  pickedIn,
  type ContinuationRow,
  type LiveGroupState,
  type MetaRow,
  type PlanRow,
  type PlanTransient,
  type QuestionRow,
  type ThinkingRow,
  type TodoRow,
  type ToolRow,
  type TurnFoldRow,
  type WorkGroupRow,
  type WorkingRow,
  type WorkLeaf,
  type WorkPicture,
} from "./timeline.logic";
import { basename } from "../store/preview.logic";
import { useRowBody } from "./stream-body";

/**
 * The row views for text mode. Each maps ONE canonical item type to the shape
 * that reads best for it: a command shows its output split into stdout and
 * stderr, a file change shows its diff, a todo list shows checkboxes.
 *
 * The visual grammar follows T3 Code's chat timeline — a compact line that
 * expands, tools kept visually quieter than prose — but every component here is
 * written for Solid; upstream's are React and do not port.
 */

/** The glyph for a canonical item type. Deliberately one column wide. */
export const ITEM_GLYPH: Record<ItemType, string> = {
  command_execution: "$",
  file_change: "✎",
  file_read: "◇",
  web_search: "⌕",
  image_view: "▣",
  mcp_tool_call: "⧉",
  collab_agent_tool_call: "◈",
  todo: "☑",
  question: "?",
  plan: "▤",
  skill: "⌘",
  dynamic_tool_call: "•",
};

export const ITEM_NOUN: Record<ItemType, string> = {
  command_execution: "Command",
  file_change: "Edit",
  file_read: "Read",
  web_search: "Search",
  image_view: "Image",
  mcp_tool_call: "MCP",
  collab_agent_tool_call: "Agent",
  todo: "Todo",
  question: "Question",
  plan: "Plan",
  skill: "Skill",
  dynamic_tool_call: "Tool",
};

export function formatDuration(ms: number | undefined): string {
  if (!ms || ms <= 0) return "";
  const s = Math.round(ms / 1000);
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  return `${m}m ${s % 60}s`;
}

/** 12.3k, the way a token count is easiest to read at a glance. */
export function formatTokens(n: number): string {
  if (n < 1000) return String(n);
  return `${(n / 1000).toFixed(n < 10_000 ? 1 : 0)}k`;
}

/**
 * 16.6 kB. What a collapsed skill body says about its own size.
 *
 * kB rather than KiB: these are character counts of prose, and the point is a
 * sense of scale, not an exact figure. The loads on this box run 3.1 kB median
 * to 23.3 kB, so one decimal below 10 and none above is all the precision the
 * number carries.
 */
export function formatCharCount(n: number): string {
  if (n < 1000) return `${n} B`;
  const k = n / 1000;
  return `${k.toFixed(k < 10 ? 1 : 0)} kB`;
}

/** 15:38 — a wall clock, in the reader's own locale and zone. */
export function clockTime(atMs: number): string {
  return new Date(atMs).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
}

// ---------------------------------------------------------------------------

/**
 * A thought on its own, outside any work group, drawn as a work group draws
 * one (T3 Code's step): the brain, the thought's words on one line, and the
 * full text one press away. "Thinking" with a spinner while it has no words.
 */
export const ThinkingRowView: Component<{ row: ThinkingRow }> = (props) => {
  const [open, setOpen] = createSignal(false);
  const body = useRowBody(() => props.row);
  const line = () => thoughtLine(body());
  return (
    <div
      class="tl-row tl-row-thinking"
      data-eid={props.row.id}
      data-streaming={props.row.streaming ? "" : undefined}
      classList={{ "tl-open": open() }}
    >
      <button
        type="button"
        class="tl-thinking-head"
        aria-expanded={open()}
        onClick={() => setOpen((v) => !v)}
      >
        <GroupIconSvg icon="thought" class="tl-group-call-ico" />
        <span class="tl-sr-only">{props.row.streaming ? "Thinking" : "Thought"}</span>
        <Show
          when={line()}
          fallback={
            <span class="tl-group-call-label tl-step-placeholder">
              {props.row.streaming ? "Thinking" : "Thought"}
            </span>
          }
        >
          <span class="tl-group-call-label tl-thinking-preview" title={line()}>
            {line()}
          </span>
        </Show>
        <span class="tl-group-call-st">
          <Show when={props.row.streaming}>
            <GroupSpinner />
          </Show>
        </span>
        <StepChevron />
      </button>
      <Show when={open()}>
        <div class="tl-thinking-body">
          <Markdown text={body()} streaming={props.row.streaming} />
        </div>
      </Show>
    </div>
  );
};

const DiffView: Component<{ payload: unknown }> = (props) => {
  const hunks = createMemo(() => diffHunks(props.payload));
  return (
    <Show when={hunks().length > 0}>
      <div class="tl-diff">
        <For each={hunks()}>
          {(h) => (
            <>
              <div class="tl-diff-hunk">{h.header}</div>
              <For each={h.lines}>
                {(l) => (
                  <div
                    class="tl-diff-line"
                    data-sign={l.sign === " " ? "ctx" : l.sign === "+" ? "add" : "del"}
                  >
                    <span class="tl-diff-sign">{l.sign}</span>
                    <span class="tl-diff-text">{l.text}</span>
                  </div>
                )}
              </For>
            </>
          )}
        </For>
      </div>
    </Show>
  );
};

const CommandOutputView: Component<{
  payload: unknown;
  fallback: string;
  /** The call failed. With no stderr to point at, the output IS the error. */
  isError?: boolean;
}> = (props) => {
  const out = createMemo(() => commandOutput(props.payload, props.fallback));
  return (
    <Show when={out()}>
      {(o) => (
        <>
          <Show when={o().stdout}>
            <Show when={props.isError && !o().stderr}>
              <div class="tl-tool-section-label">output (error)</div>
            </Show>
            <pre class="tl-code" classList={{ "tl-code-error": !!props.isError && !o().stderr }}>
              {o().stdout}
            </pre>
          </Show>
          <Show when={o().stderr}>
            <div class="tl-tool-section-label">stderr</div>
            <pre class="tl-code tl-code-error">{o().stderr}</pre>
          </Show>
          <Show when={o().interrupted}>
            <div class="tl-tool-note">interrupted</div>
          </Show>
          <Show when={!o().stdout && !o().stderr}>
            <div class="tl-tool-note">no output</div>
          </Show>
        </>
      )}
    </Show>
  );
};

/**
 * A skill load, marked as one.
 *
 * Viktor asked for a skill to be visibly a skill (2026-09-04) and for the card
 * to carry the name and nothing else. It is deliberately NOT expandable: the
 * body it stands in for is a median 3.1 kB and up to 23.3 kB of prose the reader
 * never wrote, and the Skills overlay renders SKILL.md properly for anyone who
 * does want to read one.
 *
 * One card for two records. `deriveRows` folds the `meta:skill` event's size
 * onto the `Skill` call, so the size here is what was collapsed — and it is
 * absent when the call FAILED, since no body is injected for a skill whose name
 * does not resolve.
 */
export const SkillRowView: Component<{ row: ToolRow }> = (props) => (
  <div
    class="tl-row tl-row-skill"
    data-eid={props.row.id}
    data-failed={props.row.isError ? "true" : undefined}
  >
    <span class="tl-skill-kind">
      <span class="tl-skill-glyph" aria-hidden="true">
        {ITEM_GLYPH.skill}
      </span>
      skill
    </span>
    <span class="tl-skill-title" title={props.row.detail || undefined}>
      {props.row.label || "a skill"}
    </span>
    <span class="tl-skill-meta">
      <Show when={props.row.isError}>
        <span class="tl-skill-failed">did not load</span>
      </Show>
      <Show when={!props.row.isError && props.row.bytes}>
        <span>{formatCharCount(props.row.bytes!)} collapsed</span>
      </Show>
      <Show when={props.row.at}>
        <span>{clockTime(props.row.at!)}</span>
      </Show>
    </span>
  </div>
);

/** One tool-row thumbnail: where its bytes come from and what it is called. */
interface Thumb {
  src: string;
  alt: string;
  kind: PictureKind;
}

/**
 * What an opened call shows: the diff for an edit, a command's output split
 * into stdout and stderr, anything else's output, "Show full output" for a
 * result the wire capped, and the raw input. ToolRowView opens into it, and so
 * does a call row inside a work group, so a group hides no detail a tool row
 * had.
 */
const ToolDetail: Component<{
  row: ToolRow;
  /** The result is only pictures, which the caller draws as thumbnails. */
  pictureOnly: boolean;
  /** Fetch the full payload for a result the wire capped. */
  onLoadFull?: (toolId: string) => Promise<string | null>;
}> = (props) => {
  const [full, setFull] = createSignal<string | null>(null);
  const [loading, setLoading] = createSignal(false);
  const loadFull = async () => {
    if (!props.onLoadFull || !props.row.toolId || loading()) return;
    setLoading(true);
    setFull(await props.onLoadFull(props.row.toolId));
    setLoading(false);
  };
  return (
    <div class="tl-tool-raw">
      <Show when={props.row.detail && props.row.detail !== props.row.label}>
        <div class="tl-tool-detail">{props.row.detail}</div>
      </Show>
      <Show when={props.row.itemType === "file_change"}>
        <DiffView payload={props.row.payload} />
      </Show>
      <Show when={props.row.itemType === "command_execution"}>
        <CommandOutputView
          payload={props.row.payload}
          fallback={props.row.result ?? ""}
          isError={props.row.isError}
        />
      </Show>
      <Show
        when={
          props.row.itemType !== "file_change" &&
          props.row.itemType !== "command_execution" &&
          props.row.result !== undefined &&
          !props.pictureOnly
        }
      >
        <>
          <div class="tl-tool-section-label">output{props.row.isError ? " (error)" : ""}</div>
          <pre class="tl-code" classList={{ "tl-code-error": props.row.isError }}>
            {props.row.result}
          </pre>
        </>
      </Show>
      <Show when={props.row.truncated}>
        <Show
          when={full()}
          fallback={
            <button type="button" class="tl-linkbtn" onClick={loadFull} disabled={loading()}>
              {loading() ? "Loading…" : "Show full output"}
            </button>
          }
        >
          <pre class="tl-code">{full()}</pre>
        </Show>
      </Show>
      <details class="tl-tool-input">
        <summary>input</summary>
        <pre class="tl-code">{props.row.input}</pre>
      </details>
    </div>
  );
};

/** The +added −removed an edit made, or null for any other call. */
function editStat(row: ToolRow): { added: number; removed: number } | null {
  if (row.itemType !== "file_change") return null;
  const stat = diffStat(diffHunks(row.payload));
  return stat.added || stat.removed ? stat : null;
}

/** The file a call names, for its preview chip and its thumbnails' names. */
const callPath = (row: ToolRow): string => row.changedFiles[0] ?? row.detail;

/** Whether a call names a file the preview overlay can open. */
const canPreview = (row: ToolRow): boolean =>
  (row.itemType === "file_change" || row.itemType === "file_read") && callPath(row).startsWith("/");

export const ToolRowView: Component<{
  row: ToolRow;
  /** the session, whose transcript holds a result's picture blocks. */
  session?: string;
  /** the effective OS user, which decides whether a store path is ours. */
  me?: string;
  onOpenPreview?: (path: string) => void;
  /** Fetch the full payload for a result the wire capped. */
  onLoadFull?: (toolId: string) => Promise<string | null>;
  /** Rendered for a subagent's nested rows. */
  renderChild?: (row: ToolRow["children"][number]) => unknown;
}> = (props) => {
  const owner = useSessionOwner();
  const [open, setOpen] = createSignal(false);

  const status = () => (!props.row.done ? "running" : props.row.isError ? "error" : "ok");
  const tick = () => (!props.row.done ? "…" : props.row.isError ? "✗" : "✓");
  const stat = createMemo(() => editStat(props.row));
  const path = () => callPath(props.row);
  const previewable = () => props.onOpenPreview && canPreview(props.row);

  /**
   * The pictures this call handed back, as small thumbnails (2026-09-24,
   * reversing the August design's decision 8, which kept tool rows to their
   * path). A Read of an image returns only the picture, so the row used to
   * show 8 KiB of its base64 as output; a screenshot tool writes a file and
   * links it relative to where Claude was started. The first is read back from
   * the transcript by index, the second from disk by the absolute path the
   * server resolved. Either needs what it reads from: a session for a block,
   * an address for a file.
   */
  const thumbs = createMemo<Thumb[]>(() => {
    const out: Thumb[] = [];
    const toolId = props.row.toolId;
    if (props.session && toolId) {
      const alt = basename(path()) || "Picture";
      for (const ref of props.row.images ?? []) {
        out.push({
          src: withOwner(toolImageUrl(props.session, toolId, ref.n), owner),
          alt,
          kind: "block",
        });
      }
    }
    for (const file of props.row.files ?? []) {
      const src = contentUrlFor(file, props.me ?? "");
      if (src) out.push({ src, alt: basename(file), kind: "file" });
    }
    return out;
  });
  /** A result that is only pictures has nothing for the output block to say. */
  const pictureOnly = () => thumbs().length > 0 && !props.row.result;

  return (
    <div
      class="tl-row tl-row-tool"
      data-eid={props.row.id}
      data-status={status()}
      data-item={props.row.itemType}
    >
      <div class="tl-tool-head">
        <button
          type="button"
          class="tl-tool-toggle"
          aria-expanded={open()}
          onClick={() => setOpen((v) => !v)}
        >
          <span class="tl-tool-glyph" data-item={props.row.itemType}>
            {ITEM_GLYPH[props.row.itemType]}
          </span>
          <span class="tl-tool-name">{ITEM_NOUN[props.row.itemType]}</span>
          <span class="tl-tool-label" title={props.row.label}>
            {props.row.label || props.row.tool || "tool"}
          </span>
        </button>
        <Show when={stat()}>
          {(s) => (
            <span class="tl-diff-stat">
              <span class="tl-diff-add">+{s().added}</span>
              <span class="tl-diff-del">−{s().removed}</span>
            </span>
          )}
        </Show>
        <Show when={previewable()}>
          <button
            type="button"
            class="tl-tool-pathchip"
            title={`Preview ${path()}`}
            onClick={() => props.onOpenPreview?.(path())}
          >
            {basename(path())}
          </button>
        </Show>
        <span class="tl-tool-tick" data-status={status()}>
          {tick()}
        </span>
      </div>

      {/* Outside the expanded part, so a picture shows while the row is
          folded: looking at it is the reason to open the row at all. A
          thumbnail that cannot be read simply goes, and the row keeps its
          label and its path chip. */}
      <Show when={thumbs().length > 0}>
        <div class="tl-tool-thumbs">
          <For each={thumbs()}>
            {(t) => <Picture src={t.src} alt={t.alt} size="thumb" source="tool" kind={t.kind} />}
          </For>
        </div>
      </Show>

      {/* A subagent's work is nested, not interleaved: its rows belong to the
          call that spawned it and read as a sub-timeline. */}
      <Show when={props.row.children.length > 0}>
        <div class="tl-subagent">
          <For each={props.row.children}>{(c) => <>{props.renderChild?.(c)}</>}</For>
        </div>
      </Show>

      <Show when={open()}>
        <ToolDetail row={props.row} pictureOnly={pictureOnly()} onLoadFull={props.onLoadFull} />
      </Show>
    </div>
  );
};

export const TodoRowView: Component<{ row: TodoRow }> = (props) => {
  const done = () => props.row.steps.filter((s) => s.status === "completed").length;
  return (
    <div class="tl-row tl-row-todo" data-eid={props.row.id}>
      <div class="tl-todo-head">
        <span class="tl-todo-count">
          {done()}/{props.row.steps.length}
        </span>
        <span class="tl-todo-title">Todos</span>
      </div>
      <ul class="tl-todo-list">
        <For each={props.row.steps}>
          {(s) => (
            <li class="tl-todo-item" data-status={s.status}>
              <span class="tl-todo-box">
                {s.status === "completed" ? "☑" : s.status === "inProgress" ? "▸" : "☐"}
              </span>
              <span class="tl-todo-text">{s.step}</span>
            </li>
          )}
        </For>
      </ul>
    </div>
  );
};

/**
 * An AskUserQuestion, as the RECORD of what was asked and chosen.
 *
 * Answering happens in the card docked above the composer (QuestionCard), which
 * walks every question rather than only the first and can carry a multi-select.
 * This row is deliberately not a second way to answer: two paths into one dialog
 * is how the same question gets answered twice, and the pane cannot tell the two
 * senders apart. While the question is pending the row shows what is being
 * asked; the card is where it is answered.
 */
export const QuestionRowView: Component<{ row: QuestionRow }> = (props) => {
  // Same control the live card has: the descriptions are clamped to two lines
  // and this shows all of them at once. They used to be a `title` attribute —
  // a hover tooltip, in a view whose main device has no hover — so the reasoning
  // behind each option was simply absent from the record.
  const [full, setFull] = createSignal(false);
  const anyDesc = () =>
    props.row.questions.some((q) => q.options.some((o) => (o.description ?? "").trim() !== ""));
  return (
    <div
      class="tl-row tl-row-question"
      data-eid={props.row.id}
      data-pending={props.row.pending ? "true" : undefined}
    >
      <For each={props.row.questions}>
        {(q, qi) => (
          <div class="tl-question">
            <div class="tl-question-head">
              <span class="tl-question-chip">{q.header || "Question"}</span>
              {/* The question text is the CARD's job while one is docked — it is a
                hundred pixels below this and set larger. Printing it here too was
                the duplication this collapse exists to remove, only quieter. What
                the transcript needs while waiting is the PLACE the question
                occupies; the words arrive when it becomes the record. */}
              <Show when={!props.row.pending}>
                <span class="tl-question-text">{q.question}</span>
              </Show>
            </div>
            {/* While the answer is still being given, this row is not the record
              yet — the card docked above the composer is asking the very same
              question, and rendering the options here too showed the whole thing
              twice, a card's height apart. It says what is being asked and where
              the answer is going, and becomes the full record when one lands. */}
            <Show when={props.row.pending}>
              <div class="tl-question-answering">answering below…</div>
            </Show>
            <Show when={!props.row.pending}>
              <div class="tl-question-options" data-full={full() ? "true" : undefined}>
                <For each={q.options}>
                  {(o, oi) => (
                    <div
                      class="tl-question-option"
                      data-chosen={
                        pickedIn(props.row.answers[qi()], o.label, q) ? "true" : undefined
                      }
                    >
                      <span class="tl-option-key">{oi() + 1}</span>
                      <span class="tl-option-label">{o.label}</span>
                      <Show when={o.description}>
                        <span class="tl-option-desc">{o.description}</span>
                      </Show>
                    </div>
                  )}
                </For>
              </div>
            </Show>
            <Show when={!props.row.pending && anyDesc()}>
              <button type="button" class="tl-question-full" onClick={() => setFull((v) => !v)}>
                {full() ? "Show less" : "Show all"}
              </button>
            </Show>
            <Show when={!props.row.pending && props.row.answers[qi()]}>
              {(answer) => <div class="tl-question-answer">answered: {answer()}</div>}
            </Show>
            {/* Asked, never answered, and no longer on screen — Claude Code takes
              a dialog down when something else claims the turn and re-asks.
              Saying so beats a row that keeps the live-dialog look for the rest
              of the session. */}
            <Show when={props.row.superseded}>
              <div class="tl-question-answer">unanswered — the session moved on</div>
            </Show>
          </div>
        )}
      </For>
      {/* "Chat about this" answers none of the questions, so the words go
        under all of them, once (deployed review round 1 of the T3 pass). */}
      <Show when={props.row.replied !== undefined}>
        <div class="tl-question-answer">
          {props.row.replied
            ? `replied instead: ${props.row.replied}`
            : "not answered: you chose to talk about it instead"}
        </div>
      </Show>
    </div>
  );
};

/**
 * A plan put up for approval, and what became of it
 * (docs/plans/2026-09-24-text-composer-redesign.md, "Outcomes in the
 * timeline").
 *
 * Pending, it shows the whole plan. While the plan card is docked below, the
 * card is showing the same plan with its choices, so the row shrinks to one
 * line saying where to look. Once answered, the header says how, and the body
 * folds to its first line: the plan was read when it was answered, and a long
 * one would otherwise stand between the reader and what Claude did with it.
 *
 * `transient` is this client's own answer, applied and not in the transcript
 * yet (shownPlanOutcome). It wins over the docked stub, since the card
 * undocks the moment the answer applies.
 */
export const PlanRowView: Component<{
  row: PlanRow;
  /** The plan card docked above the composer is showing this row's plan. */
  docked?: boolean;
  transient?: PlanTransient;
}> = (props) => {
  const outcome = createMemo(() => shownPlanOutcome(props.row, props.transient));
  const open = () => outcome().kind === "pending";
  const stub = () => open() && props.docked === true;
  const summary = createMemo(() => planSummary(props.row.body));
  const [expanded, setExpanded] = createSignal(false);
  /* The folded line is cut off with an ellipsis. A plan written as one long
     paragraph has no second line for `summary().more` to see, yet on a phone
     most of it sits past the ellipsis, so the row measures its own line. The
     value holds while the plan is expanded and the line is not in the DOM. */
  const [cut, setCut] = createSignal(false);
  const watchSummary = (el: HTMLDivElement) => {
    const measure = () => setCut(el.scrollWidth > el.clientWidth + 1);
    queueMicrotask(measure);
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    onCleanup(() => ro.disconnect());
  };
  const feedback = () => {
    const o = outcome();
    return o.kind === "sent-back" ? o.feedback : "";
  };
  return (
    <div
      class="tl-row tl-row-plan"
      data-eid={props.row.id}
      data-outcome={outcome().kind}
      data-docked={stub() ? "true" : undefined}
    >
      <div class="tl-plan-head">
        <Show
          when={open()}
          fallback={
            <span class="tl-plan-outcome" data-outcome={outcome().kind}>
              {planHeader(outcome())}
            </span>
          }
        >
          <span class="tl-plan-chip">Plan</span>{" "}
          <span class="tl-plan-state">
            waiting for your approval{stub() ? " · shown below" : ""}
          </span>
        </Show>
      </div>
      <Show when={feedback()}>
        <blockquote class="tl-plan-feedback">{feedback()}</blockquote>
      </Show>
      <Show when={!stub()}>
        <Show
          when={open() || expanded()}
          fallback={
            <div class="tl-plan-summary" ref={watchSummary}>
              {summary().line}
            </div>
          }
        >
          <div class="tl-plan-body">
            <Markdown text={props.row.body} />
          </div>
        </Show>
        <Show when={!open() && (summary().more || cut())}>
          <button
            type="button"
            class="tl-linkbtn tl-plan-toggle"
            aria-expanded={expanded()}
            data-scroll-anchor-ignore
            onClick={() => setExpanded((v) => !v)}
          >
            {expanded() ? "Hide plan" : "Show plan"}
          </button>
        </Show>
      </Show>
    </div>
  );
};

/**
 * The first record of a conversation the plan approval started by clearing the
 * context (docs/plans/2026-09-24-text-composer-redesign.md, "After clear
 * context"): a marker saying the context was cleared, the approved plan as a
 * resolved plan row, and the reader's feedback when the approval carried some.
 * It stands in for the "Implement the following plan: …" message the CLI
 * wrote, which is not drawn.
 */
export const ContinuationRowView: Component<{ row: ContinuationRow }> = (props) => (
  <div class="tl-row tl-row-continuation" data-eid={props.row.id}>
    <div class="tl-continuation-marker">
      <span class="tl-meta-rule" />
      <span class="tl-continuation-marker-text">Context cleared · carrying out the plan</span>
      <span class="tl-meta-rule" />
    </div>
    <PlanRowView row={props.row.plan} />
    <Show when={props.row.feedback}>
      <div class="tl-continuation-feedback">
        <span class="tl-continuation-caption">With your feedback</span>
        <blockquote class="tl-plan-feedback">{props.row.feedback}</blockquote>
      </div>
    </Show>
  </div>
);

/* Keyed by the whole MetaKind because the wire contract carries all of them.
   `mode` and `permission-mode` no longer reach this view: deriveRows drops
   them, since the model sheet already shows the mode in force. The
   record stays total so a new kind cannot be added without a label. */
const META_LABEL: Record<MetaRow["meta"], string> = {
  mode: "mode",
  "permission-mode": "permissions",
  // Dropped by deriveRows since 2026-09-24: a queued prompt is a ghost bubble
  // at the end of the timeline while it waits, and its own row once taken.
  queued: "queued",
  // deriveRows drops these three, the way it drops the mode kinds — they are
  // bookkeeping for the queue list. The record stays total so a new kind
  // cannot be added without a label.
  unqueued: "left the queue",
  dequeued: "taken from the queue",
  "queue-cleared": "queue cleared",
  skill: "skill",
  compact: "context compacted",
  "hook-error": "hook failed",
  // Dropped by deriveRows as well: what the pane says about a blocking question
  // is state, and the answer card is where it shows.
  asking: "waiting for an answer",
  // deriveRows drops it: the question card is where a held question shows.
  held: "held",
  // Dropped by deriveRows too: the reading belongs to the model sheet's
  // context line, and one row per settled turn would divide the whole
  // transcript.
  context: "context",
  // Dropped by deriveRows for the same reason as the mode: which model is
  // answering is state, and the composer's model button shows it.
  model: "model",
  // Dropped by deriveRows as well: a command the CLI ran itself shows where
  // its effect lands, and the event is there for the pending bubble.
  command: "command",
  // deriveRows drops it and the prompt it names: a prompt a Stop took back
  // left the conversation.
  rewound: "taken back",
  // Dropped by deriveRows: the files of the pictures a prompt attached, for
  // the composer's history (promptHistory).
  "picture-source": "picture",
};

export const MetaRowView: Component<{ row: MetaRow }> = (props) => (
  <div class="tl-row tl-row-meta" data-eid={props.row.id} data-meta={props.row.meta}>
    {/* One centred muted line, the T3 pass's note (2026-09-27); it was a rule
        either side of the words until then. `title` because the text is
        clamped to three lines (app.css): a marker row is not where a reader
        should have to read a long value. The `queued` rows that carried whole
        prompts were the reason for the clamp, and are ghost bubbles now
        (MessagesTimeline). */}
    <span class="tl-meta-text" title={props.row.body || undefined}>
      {META_LABEL[props.row.meta]}
      <Show when={props.row.body && props.row.meta !== "compact"}>
        {" · "}
        <span class="tl-meta-value">{props.row.body}</span>
      </Show>
    </span>
  </div>
);

/**
 * The open turn's working row, drawn only in an agent's drill-in
 * (AgentTranscript), whose calls are rows of their own rather than work
 * groups. A session's own timeline draws the live group at its end instead
 * (LiveRowView, or the running WorkGroupRowView; 2026-09-27).
 */
export const WorkingRowView: Component<{ row: WorkingRow; now: number }> = (props) => {
  const elapsed = () => {
    const from = props.row.toolStartedAt ?? props.row.startedAt;
    if (!from || !props.now) return "";
    return formatDuration(props.now - from);
  };
  return (
    <div
      class="tl-row tl-row-working"
      data-waiting={props.row.waiting ? "true" : undefined}
      aria-live="polite"
    >
      <span class="tl-working-dot" />
      <span class="tl-working-text">
        <Show
          when={props.row.toolLabel}
          fallback={props.row.waiting ? "Waiting for you" : "Working…"}
        >
          <span class="tl-working-tool">{props.row.tool}</span>
          <span class="tl-working-label">{props.row.toolLabel}</span>
        </Show>
      </span>
      <Show when={elapsed()}>
        <span class="tl-working-elapsed">{elapsed()}</span>
      </Show>
      <Show when={props.row.steps > 1}>
        <span class="tl-working-steps">{props.row.steps} steps</span>
      </Show>
    </div>
  );
};

// ---------------------------------------------------------------------------
// Work groups (the T3 pass, 2026-09-27; docs/plans/2026-09-27-text-view-t3-pass.md).

/**
 * The icons a work group draws: T3 Code's, which are Lucide's (ISC licence,
 * lucide-react 1.81.0), each flattened to one path on Lucide's 24px grid.
 */
const GROUP_ICON = {
  command: "M12 19h8M4 17l6-6-6-6",
  edit: "M12 3H5a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7M18.375 2.625a1 1 0 0 1 3 3l-9.013 9.014a2 2 0 0 1-.853.505l-2.873.84a.5.5 0 0 1-.62-.62l.84-2.873a2 2 0 0 1 .506-.852z",
  read: "M2.062 12.348a1 1 0 0 1 0-.696 10.75 10.75 0 0 1 19.876 0 1 1 0 0 1 0 .696 10.75 10.75 0 0 1-19.876 0M9 12a3 3 0 1 0 6 0a3 3 0 1 0 -6 0",
  search: "M21 21l-4.34-4.34M3 11a8 8 0 1 0 16 0a8 8 0 1 0 -16 0",
  web: "M2 12a10 10 0 1 0 20 0a10 10 0 1 0 -20 0M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20M2 12h20",
  picture:
    "M5 3h14a2 2 0 0 1 2 2v14a2 2 0 0 1 -2 2h-14a2 2 0 0 1 -2 -2v-14a2 2 0 0 1 2 -2zM7 9a2 2 0 1 0 4 0a2 2 0 1 0 -4 0M21 15l-3.086-3.086a2 2 0 0 0-2.828 0L6 21",
  thought:
    "M12 18V5M15 13a4.17 4.17 0 01-3-4 4.17 4.17 0 01-3 4M17.707 6.294A3 3 0 1012 5a3 3 0 10-5.707 1.294M17.996 5.125a4 4 0 012.526 5.77M18 18a4 4 0 002-7.465M19.967 17.482a4 4 0 11-7.967.517 4 4 0 11-7.967-.517M6 18a4 4 0 01-2-7.465M6.004 5.125a4 4 0 00-2.526 5.77",
  agent:
    "M12 8V4H8M6 8h12a2 2 0 0 1 2 2v8a2 2 0 0 1 -2 2h-12a2 2 0 0 1 -2 -2v-8a2 2 0 0 1 2 -2zM2 14h2M20 14h2M15 13v2M9 13v2",
  todo: "M13 5h8M13 12h8M13 19h8M3 17l2 2 4-4M4 4h4a1 1 0 0 1 1 1v4a1 1 0 0 1 -1 1h-4a1 1 0 0 1 -1 -1v-4a1 1 0 0 1 1 -1z",
  skill:
    "M12 5v16M20.001 19A2 2 0 0022 17V5a2 2 0 00-1.999-2L16 3.002A5 5 0 0012 5a5 5 0 00-4-2H4a2 2 0 00-2 2v12a2 2 0 001.999 2H8a5 5 0 014 2 5 5 0 014-2z",
  tools:
    "M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.106-3.105c.32-.322.863-.22.983.218a6 6 0 0 1-8.259 7.057l-7.91 7.91a1 1 0 0 1-2.999-3l7.91-7.91a6 6 0 0 1 7.057-8.259c.438.12.54.662.219.984z",
} as const;
type GroupIcon = keyof typeof GROUP_ICON;

const GroupIconSvg: Component<{ icon: GroupIcon; class: string }> = (props) => (
  <svg
    class={props.class}
    data-icon={props.icon}
    viewBox="0 0 24 24"
    fill="none"
    stroke="currentColor"
    stroke-width="2"
    stroke-linecap="round"
    stroke-linejoin="round"
    aria-hidden="true"
  >
    <path d={GROUP_ICON[props.icon]} />
  </svg>
);

/** The chevron a group's head ends on; it turns a quarter while the group is open. */
const GroupChevron: Component = () => (
  <svg
    class="tl-group-chev"
    viewBox="0 0 12 12"
    fill="none"
    stroke="currentColor"
    stroke-width="1.7"
    stroke-linecap="round"
    stroke-linejoin="round"
    aria-hidden="true"
  >
    <path d="m4.4 2.6 3.4 3.4-3.4 3.4" />
  </svg>
);

/** What one row of an open group calls itself: its icon and its verb. */
/**
 * The word a call that never finished is named by: what it asked to do. A
 * declined or stopped call read "Ran echo bye … declined" (round 7,
 * 2026-09-28), and "Ran" said it ran.
 */
const ASKED_WORD: Record<string, string> = {
  Ran: "Run",
  Edited: "Edit",
  Searched: "Search",
  Viewed: "View",
  Loaded: "Load",
  Used: "Use",
};

/** The word for a call still in flight: "Running ls", not "Ran ls". */
const RUNNING_WORD: Record<string, string> = {
  Ran: "Running",
  Edited: "Editing",
  Read: "Reading",
  Searched: "Searching",
  Viewed: "Viewing",
  Loaded: "Loading",
  Used: "Using",
};

function callKind(leaf: WorkLeaf): { icon: GroupIcon; word: string } {
  if (leaf.kind === "thinking") return { icon: "thought", word: "Thought" };
  switch (leaf.itemType) {
    case "command_execution":
      return { icon: "command", word: "Ran" };
    case "file_change":
      return { icon: "edit", word: "Edited" };
    case "file_read":
      // Grep and Glob classify as reads (canonicalize), but they search.
      return leaf.tool === "Grep" || leaf.tool === "Glob"
        ? { icon: "search", word: "Searched" }
        : { icon: "read", word: "Read" };
    case "web_search":
      return { icon: "web", word: "Searched" };
    case "image_view":
      return { icon: "picture", word: "Viewed" };
    case "skill":
      return { icon: "skill", word: "Loaded" };
    case "collab_agent_tool_call":
      return { icon: "agent", word: "Agent" };
    case "todo":
      return { icon: "todo", word: "Used" };
    case "mcp_tool_call":
    case "dynamic_tool_call":
    case "question":
    case "plan":
      return { icon: "tools", word: "Used" };
  }
}

/** One thumbnail's address, or null when there is nothing to read it from. */
function thumbOf(
  p: WorkPicture,
  session: string | undefined,
  me: string | undefined,
  owner: string | undefined,
): Thumb | null {
  if (p.kind === "block") {
    if (!session) return null;
    return {
      src: withOwner(toolImageUrl(session, p.toolId, p.n), owner),
      alt: basename(p.label) || "Picture",
      kind: "block",
    };
  }
  const src = contentUrlFor(p.path, me ?? "");
  return src ? { src, alt: basename(p.path), kind: "file" } : null;
}

/**
 * The pictures a group's calls handed back, as 76px thumbnails under it, drawn
 * whether the group is open or folded: looking at them is often the reason to
 * read the group at all. One press opens the lightbox, which tells telemetry
 * the picture came from a tool, as a tool row's thumbnail always has.
 */
const WorkPictures: Component<{
  pictures: readonly WorkPicture[];
  session?: string;
  me?: string;
}> = (props) => {
  const owner = useSessionOwner();
  const thumbs = createMemo(() =>
    props.pictures.flatMap((p) => thumbOf(p, props.session, props.me, owner) ?? []),
  );
  return (
    <Show when={thumbs().length > 0}>
      <div class="tl-group-pics">
        <For each={thumbs()}>
          {(t) => <Picture src={t.src} alt={t.alt} size="thumb" source="tool" kind={t.kind} />}
        </For>
      </div>
    </Show>
  );
};

/** The spinner a running group and its call in flight wear. */
const GroupSpinner: Component = () => <span class="tl-group-spin" aria-hidden="true" />;

/**
 * A thought as one line, as T3 Code draws it: its words run together and cut
 * by the row, or the bare "Thinking" / "Thought" while it has none.
 */
export function thoughtLine(text: string): string {
  return text
    .replace(/\*\*|__|`/g, "")
    .replace(/^#+\s*/gm, "")
    .replace(/\s+/g, " ")
    .trim();
}

/** The chevron a step ends on, shown on hover; it turns a quarter while open. */
const StepChevron: Component = () => (
  <svg
    class="tl-step-chev"
    viewBox="0 0 24 24"
    fill="none"
    stroke="currentColor"
    stroke-width="2"
    stroke-linecap="round"
    stroke-linejoin="round"
    aria-hidden="true"
  >
    <path d="m9 18 6-6-6-6" />
  </svg>
);

/**
 * One call in an open group, as T3 Code draws a step: its icon, then what it
 * is (the command, the file, the thought's own words), and on the right the
 * edit's line counts, a cross, or a spinner while it runs, then a chevron.
 * The verb ("Ran", "Read") is for screen readers only; the icon says it.
 * Pressing it opens the same detail a tool row opens into.
 */
const WorkCallRow: Component<{
  leaf: WorkLeaf;
  me?: string;
  onOpenPreview?: (path: string) => void;
  onLoadFull?: (toolId: string) => Promise<string | null>;
  renderChild?: (row: ToolRow["children"][number]) => unknown;
}> = (props) => {
  const [open, setOpen] = createSignal(false);
  const kind = () => callKind(props.leaf);
  const call = () => (props.leaf.kind === "tool" ? props.leaf : null);
  const thought = useRowBody(() =>
    props.leaf.kind === "thinking" ? props.leaf : { id: props.leaf.id, body: "" },
  );
  const status = () => {
    const c = call();
    if (!c) return props.leaf.kind === "thinking" && props.leaf.streaming ? "running" : "ok";
    if (!c.done) return "running";
    if (stoppedCall(c)) return "stopped";
    if (declinedCall(c)) return "declined";
    return c.isError ? "error" : "ok";
  };
  const word = () => {
    const w = kind().word;
    if (status() === "running") return call() ? (RUNNING_WORD[w] ?? w) : "Thinking";
    return status() === "stopped" || status() === "declined" ? (ASKED_WORD[w] ?? w) : w;
  };
  const label = () => {
    const leaf = props.leaf;
    if (leaf.kind === "thinking") return thoughtLine(thought());
    return leaf.label || leaf.tool || "tool";
  };
  const stat = createMemo(() => {
    const c = call();
    return c ? editStat(c) : null;
  });
  return (
    <div
      class="tl-group-call"
      data-eid={props.leaf.id}
      data-status={status()}
      data-open={open() ? "" : undefined}
    >
      <button
        type="button"
        class="tl-group-call-head"
        aria-expanded={open()}
        onClick={() => setOpen((v) => !v)}
      >
        <GroupIconSvg icon={kind().icon} class="tl-group-call-ico" />
        <span class="tl-group-call-kind tl-sr-only">{word()}</span>
        <Show
          when={label()}
          fallback={<span class="tl-group-call-label tl-step-placeholder">{word()}</span>}
        >
          <span class="tl-group-call-label" title={label()}>
            {label()}
          </span>
        </Show>
        <span class="tl-group-call-st">
          <Show when={status() === "running"}>
            <GroupSpinner />
          </Show>
          <Show when={status() === "error"}>
            <span class="tl-group-call-err">✗</span>
          </Show>
          <Show when={status() === "declined"}>
            <span class="tl-group-call-declined">declined</span>
          </Show>
          <Show when={status() === "stopped"}>
            <span class="tl-group-call-declined">stopped</span>
          </Show>
          {/* A call that went through says nothing more, as in T3 Code: an
              edit says how many lines it changed. */}
          <Show when={status() === "ok" && stat()}>
            {(s) => (
              <>
                <span class="tl-diff-add">+{s().added}</span>
                <Show when={s().removed}>
                  <span class="tl-diff-del">−{s().removed}</span>
                </Show>
              </>
            )}
          </Show>
        </span>
        <StepChevron />
      </button>
      <Show when={open()}>
        <div class="tl-group-call-detail">
          <Show
            when={call()}
            fallback={
              <div class="tl-thinking-body">
                <Markdown text={thought()} streaming={status() === "running"} />
              </div>
            }
          >
            {(c) => (
              <>
                <Show when={props.onOpenPreview && canPreview(c())}>
                  <button
                    type="button"
                    class="tl-tool-pathchip"
                    title={`Preview ${callPath(c())}`}
                    onClick={() => props.onOpenPreview?.(callPath(c()))}
                  >
                    {basename(callPath(c()))}
                  </button>
                </Show>
                <Show when={c().children.length > 0}>
                  <div class="tl-subagent">
                    <For each={c().children}>{(r) => <>{props.renderChild?.(r)}</>}</For>
                  </div>
                </Show>
                <ToolDetail
                  row={c()}
                  pictureOnly={
                    ((c().images?.length ?? 0) > 0 || (c().files?.length ?? 0) > 0) && !c().result
                  }
                  onLoadFull={props.onLoadFull}
                />
              </>
            )}
          </Show>
        </div>
      </Show>
    </div>
  );
};

/** A live state the running group draws: the open turn's, working or waiting. */
type OpenLive = Extract<LiveGroupState, { kind: "working" | "waiting" }>;

/** The live state, when it is one a group or a row draws. */
const openLive = (s: LiveGroupState | undefined): OpenLive | undefined =>
  s && (s.kind === "working" || s.kind === "waiting") ? s : undefined;

/**
 * The left of a live head: a spinner while Claude works or clears the context,
 * a still dot in the awaiting colour while it waits on the reader, since a
 * spinner is what says work is happening.
 */
const LiveMark: Component<{ kind: LiveGroupState["kind"] }> = (props) => (
  <Show when={props.kind === "waiting"} fallback={<GroupSpinner />}>
    <span class="tl-live-dot" aria-hidden="true" />
  </Show>
);

/** The call in flight, when the live state names one (timeline.logic `liveCall`). */
const callOf = (s: LiveGroupState | undefined): LiveCall | null =>
  s?.kind === "working" ? liveCall(s) : null;

/** The icon a live head wears: the call in flight's kind, or the group's tools. */
const liveIcon = (s: LiveGroupState | undefined): GroupIcon =>
  callOf(s)?.icon ?? (s?.kind === "working" && s.streaming === "thinking" ? "thought" : "tools");

/**
 * What a live head says: "Editing <code>session.ts</code>", "Running
 * <code>npm test</code> · Run the card tests", "Thinking…" while Claude's
 * reasoning streams, "Working…", "Waiting for you". The detail is muted and
 * gives way first when the row runs out of room.
 */
const LiveWords: Component<{ state: LiveGroupState }> = (props) => (
  <Switch>
    <Match when={props.state.kind === "clearing"}>
      Clearing the context and starting the plan…
    </Match>
    <Match when={props.state.kind === "waiting"}>Waiting for you</Match>
    <Match when={callOf(props.state)}>
      {(c) => (
        <>
          {c().verb} <code title={c().target}>{shortTarget(c().target)}</code>
          <Show when={c().detail}>
            {(d) => (
              <span class="tl-live-detail" title={d()}>
                {" "}
                · {d()}
              </span>
            )}
          </Show>
        </>
      )}
    </Match>
    <Match when={props.state.kind === "working" && props.state.streaming === "thinking"}>
      Thinking…
    </Match>
    <Match when={props.state.kind === "working"}>Working…</Match>
  </Switch>
);

/**
 * The meta on the right of a live head: "2 done · 14s" on the running group,
 * the time alone before the first call and while Claude waits. Clearing has
 * no clock: the old turn is closed and the new one has not begun.
 */
function liveMeta(s: LiveGroupState, now: number, inGroup: boolean): string {
  if (s.kind !== "working" && s.kind !== "waiting") return "";
  const t = s.since !== undefined && now > 0 ? formatDuration(Math.max(0, now - s.since)) : "";
  if (s.kind === "working" && inGroup) return t ? `${s.done} done · ${t}` : `${s.done} done`;
  return t;
}

/**
 * The live row at the end of the conversation, for the states no running
 * group carries: before the first call ("Working…"), waiting on the reader
 * with no group at the end, and a context clear this device started. It wears
 * the group's box so it sits in the same place, and the running group takes
 * its place the moment a call starts. Nothing opens it: it holds no calls.
 */
export const LiveRowView: Component<{ state: LiveGroupState; now: number }> = (props) => (
  <div class="tl-row tl-row-live">
    <div class="tl-group-box" data-live={props.state.kind} aria-live="off">
      <div class="tl-group-head tl-live-head">
        <LiveMark kind={props.state.kind} />
        <Show when={props.state.kind !== "clearing"}>
          <GroupIconSvg icon={liveIcon(props.state)} class="tl-group-ico" />
        </Show>
        <span class="tl-group-sum">
          <LiveWords state={props.state} />
        </span>
        <Show when={liveMeta(props.state, props.now, false)}>
          {(m) => <span class="tl-group-meta">{m()}</span>}
        </Show>
      </div>
    </div>
  </div>
);

/**
 * One run of tool calls between two replies, as one bordered row: a status
 * dot, what the calls did ("Edited 2 files, ran 2 commands"), a tick and the
 * time on the right, and a chevron. Pressed, it lists one compact row per
 * call. The running group at the end of an open turn names the call in flight
 * with a spinner instead, and counts the calls done and the time so far.
 *
 * A group of the turn still running, and a group inside a settled turn's
 * opened fold, opens by itself (`openByDefault`), so the reader watches the
 * calls go by and reviews them in one press (grilled 2026-12-11). A press
 * overrides that for as long as the view lives; otherwise it follows the
 * default, so a lone group folds the moment its turn settles.
 *
 * The open state is this view's own signal. MessagesTimeline keys rows by
 * `key`, a group's is its first row's, and a row's content arrives through a
 * per-key signal, so the view outlives every append and an open group stays
 * open. The calls go through `<Index>` for the same reason: a group grows at
 * its end, so an opened call keeps its place and its state.
 */
export const WorkGroupRowView: Component<{
  row: WorkGroupRow;
  /** the session, whose transcript holds a result's picture blocks. */
  session?: string;
  /** the effective OS user, which decides whether a store path is ours. */
  me?: string;
  onOpenPreview?: (path: string) => void;
  onLoadFull?: (toolId: string) => Promise<string | null>;
  renderChild?: (row: ToolRow["children"][number]) => unknown;
  /** The live state, handed to the running group at the end of an open turn
   *  (timeline.logic `liveGroupState`). Absent, the group is settled. */
  live?: LiveGroupState;
  /** The timeline's clock, which ticks only while a turn is open. */
  now?: number;
  /** Open until the reader says otherwise: the group's turn is still running,
   *  or the group sits inside a settled turn's opened fold. */
  openByDefault?: boolean;
}> = (props) => {
  const [chosen, setChosen] = createSignal<boolean>();
  const open = () => chosen() ?? props.openByDefault === true;
  const live = () => openLive(props.live);
  /** A call with no result in a group that is not the live one, and not
   *  stopped, is waiting on the reader: the card docked below asks about it,
   *  and the live state stays off the group while a card says it. */
  const waiting = () =>
    !live() && !props.row.stopped && props.row.calls.some((c) => c.kind === "tool" && !c.done);
  const status = () =>
    props.row.hasError ? "error" : props.row.stopped ? "stopped" : waiting() ? "waiting" : "ok";
  const summary = createMemo(() => groupSummary(props.row.calls, { waiting: waiting() }));
  /** The summary already says a call was stopped, so the meta does not say
   *  it again ("Stopped 1 command · stopped"). The dot still does. */
  const saysStopped = () => props.row.calls.some((c) => c.kind === "tool" && stoppedCall(c));
  const took = () => formatDuration(props.row.durationMs);
  /** Every event the group stands for, so a search hit on a folded call lands here. */
  const eids = () => props.row.calls.map((c) => c.id).join(" ");

  return (
    <div class="tl-row tl-row-group" data-eids={eids()}>
      <div
        class="tl-group-box"
        data-open={open() ? "" : undefined}
        data-live={live()?.kind}
        aria-live={live() ? "off" : undefined}
      >
        <button
          type="button"
          class="tl-group-head"
          aria-expanded={open()}
          onClick={() => setChosen(!open())}
        >
          <Show when={live()} fallback={<span class="tl-group-dot" data-status={status()} />}>
            {(l) => <LiveMark kind={l().kind} />}
          </Show>
          <GroupIconSvg icon={liveIcon(live())} class="tl-group-ico" />
          <span class="tl-group-sum">
            <Show when={live()} fallback={summary()}>
              {(l) => <LiveWords state={l()} />}
            </Show>
          </span>
          <span class="tl-group-meta">
            <Show
              when={live()}
              fallback={
                <>
                  <Show when={status() === "error"}>
                    <span class="tl-group-failed">failed</span>
                    {took() ? " · " : ""}
                  </Show>
                  <Show when={status() === "stopped" && !saysStopped()}>
                    stopped{took() ? " · " : ""}
                  </Show>
                  <Show when={status() === "waiting"}>
                    <span class="tl-group-waiting">waiting</span>
                    {took() ? " · " : ""}
                  </Show>
                  <Show when={status() === "ok"}>
                    <span class="tl-group-okm">
                      <span class="tl-group-ok">✓</span>
                      {took() ? " · " : ""}
                    </span>
                  </Show>
                  {took()}
                </>
              }
            >
              {(l) => <>{liveMeta(l(), props.now ?? 0, true)}</>}
            </Show>
          </span>
          <GroupChevron />
        </button>
        <Show when={open()}>
          <div class="tl-group-list">
            <Index each={props.row.calls}>
              {(leaf) => (
                <WorkCallRow
                  leaf={leaf()}
                  me={props.me}
                  onOpenPreview={props.onOpenPreview}
                  onLoadFull={props.onLoadFull}
                  renderChild={props.renderChild}
                />
              )}
            </Index>
          </div>
        </Show>
      </div>
      <WorkPictures pictures={props.row.pictures} session={props.session} me={props.me} />
    </div>
  );
};

/**
 * A settled turn's fold, drawn as a work group row: what the hidden calls did
 * and how many replies it holds ("Ran 2 commands, edited 1 file, wrote 2
 * replies"), then the tick and the turn's time. It replaced Quiet line's
 * "Worked for 28s · 6 steps" with a file name and a token count on the right
 * (deployed review round 1, 2026-09-28). It stands for the replies and groups
 * it hides, so it says when one of them failed, and it carries their pictures
 * while it is shut; open, the groups under it show their own.
 */
export const TurnFoldRowView: Component<{
  row: TurnFoldRow;
  expanded: boolean;
  onToggle: (turnKey: string) => void;
  /** the session, whose transcript holds a result's picture blocks. */
  session?: string;
  /** the effective OS user, which decides whether a store path is ours. */
  me?: string;
}> = (props) => {
  const status = () => (props.row.hasError ? "error" : props.row.stopped ? "stopped" : "ok");
  const took = () => (props.row.durationMs ? formatDuration(props.row.durationMs) : "");
  return (
    <div class="tl-row tl-row-fold">
      <div class="tl-group-box" data-open={props.expanded ? "" : undefined}>
        <button
          type="button"
          class="tl-group-head tl-fold-btn"
          aria-expanded={props.expanded}
          data-has-error={props.row.hasError ? "true" : undefined}
          onClick={() => props.onToggle(props.row.turnKey)}
        >
          <span class="tl-group-dot" data-status={status()} />
          <GroupIconSvg icon="tools" class="tl-group-ico" />
          <span class="tl-group-sum tl-fold-label">{props.row.summary}</span>
          <span class="tl-group-meta">
            {/* A fold is the only thing standing for the steps it hides, so a
                hidden failure has to surface here, in words, not by colour
                alone. */}
            <Show when={status() === "error"}>
              <span class="tl-fold-error">✗ failed</span>
              {took() ? " · " : ""}
            </Show>
            <Show when={status() === "stopped"}>
              <span class="tl-fold-stopped">stopped</span>
              {took() ? " · " : ""}
            </Show>
            <Show when={status() === "ok"}>
              <span class="tl-group-okm">
                <span class="tl-group-ok">✓</span>
                {took() ? " · " : ""}
              </span>
            </Show>
            {took()}
          </span>
          <GroupChevron />
        </button>
      </div>
      <Show when={!props.expanded}>
        <WorkPictures pictures={props.row.pictures} session={props.session} me={props.me} />
      </Show>
    </div>
  );
};
