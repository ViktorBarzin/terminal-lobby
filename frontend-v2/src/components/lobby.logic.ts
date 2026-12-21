/**
 * PURE lobby-sidebar derivation + layout transforms — no DOM, no Solid, no
 * fetch. This is the testable core behind the sidebar: it turns the per-user
 * Layout + the live session list into the ordered render model, and applies the
 * reorder / group / CRUD mutations as whole-Layout transforms (the shape PUT
 * /api/layout persists, last-writer-wins).
 *
 * Contracts reproduced from the feature inventory (Category 2/3):
 *  - groups render in `groupSeq` order: the projects interleaved with the
 *    Ungrouped section at its slot (ungroupedIndex).
 *  - a project's members are its layout.sessions filtered to LIVE own sessions,
 *    in that order (dead-but-assigned refs are kept in the layout — an OOM
 *    restore regroups them — but not rendered).
 *  - Ungrouped members are layout.ungrouped (live) followed by any live own
 *    session referenced by no group. Ungrouped hides while empty but keeps its
 *    slot (the sentinel stays in the sequence for reordering/capture) — so the
 *    reorder CONTROLS must measure `visibleGroupSeqTokens`, not the raw token
 *    sequence, or they offer the user a step onto a slot nobody can see.
 *  - a session a Caller made (tmux-api sends its name as `caller`) collects in
 *    a group named after that Caller, and any other session the lobby's own
 *    create path did not make (`origin` ≠ "user") collects in the System group.
 *    The Caller groups are pinned just above System, System after every other
 *    group, and all of them hide while empty. That holds wherever the layout
 *    lists the session, a project included: dragging a card out of either
 *    stamps it `user`, so a session somebody rescued is a person's from then on.
 *  - foreign sessions (owner ≠ me) are a separate Shared-with-me list, owner-major.
 *  - the dock session (hidden scratch shell) is never rendered and never touched.
 */
import {
  isT3Session,
  SUSPENDED,
  type BackgroundWork,
  type Layout,
  type LayoutProject,
  type Session,
  type SessionGuest,
} from "../types/lobby";
import type { TitleSession } from "../notify/title";

export type GroupKind = "project" | "ungrouped" | "caller" | "system";

/**
 * What `@tl_origin` reads on a session the lobby's own create path made. Every
 * other value — a harness's `test`, or no value at all — is a system session.
 */
const ORIGIN_USER = "user";

/**
 * The System group's `name`.
 *
 * Ungrouped answers "" and identifies itself by `kind`, but a THIRD group
 * answering "" would collide with it in every map keyed by group name:
 * `captureVisibleOrder` (logic/order.logic.ts) would fold System's card order
 * into `layout.ungrouped`, and `groupRender("")` would find whichever came
 * first. A leading ':' cannot occur in a project name (NAME_RE), so this is
 * safe as a key and doubles as the collapse-store key — which is what makes
 * ProjectGroup's `collapseKey` and the store's auto-expand-on-activate land on
 * `:system` with no branch of their own. Kept in step with
 * `SYSTEM_KEY` in store/collapse.ts; this module stays free of store imports.
 */
export const SYSTEM_GROUP_NAME = ":system";

/** The token the System group occupies. Pinned last — see groupSeqTokens. */
const SYSTEM_TOKEN = "s";

/**
 * The prefix of a Caller group's `name`, which is also its collapse-store key.
 * A leading ':' keeps it clear of every project name for the reason
 * SYSTEM_GROUP_NAME gives, and the Caller's own name after it keeps two Callers
 * apart. Kept in step with `CALLER_KEY_PREFIX` in store/collapse.ts, which is
 * what makes these groups start collapsed.
 */
const CALLER_GROUP_PREFIX = ":caller:";

/** The `name` of the group a Caller's sessions collect in. */
export function callerGroupName(caller: string): string {
  return CALLER_GROUP_PREFIX + caller;
}

/** The title a Caller's group shows: the Caller's name, capitalised ("Muse"
 *  for `muse`). The credential name is the only name a Caller has. */
export function callerGroupTitle(caller: string): string {
  return caller.charAt(0).toUpperCase() + caller.slice(1);
}

/**
 * Is this a group whose members come from each session's origin rather than
 * from the layout — System, or a Caller's group? Such a group is pinned, has no
 * slot in the layout, and cannot be dropped into; dragging out of it is the
 * rescue. Every place that treats System specially asks this instead, so a
 * Caller's group never needs a branch of its own.
 */
export function isOriginGroup(g: RenderGroup): boolean {
  return g.kind === "system" || g.kind === "caller";
}

/** The same question asked of a group's name, for callers holding only that
 *  (a drop target, a collapse key). */
export function isOriginGroupName(name: string): boolean {
  return name === SYSTEM_GROUP_NAME || name.startsWith(CALLER_GROUP_PREFIX);
}

export interface RenderGroup {
  kind: GroupKind;
  /** project name; "" for ungrouped; ":system" for System; ":caller:<name>"
   *  for a Caller's group. */
  name: string;
  /** the Caller's name, on a Caller's group only. */
  caller?: string;
  /** the layout project (undefined for ungrouped). */
  project?: LayoutProject;
  /** live sessions in render order. */
  sessions: Session[];
}

export interface SidebarModel {
  /** ordered groups: the ungrouped sentinel at its slot, the Caller groups
   *  pinned in name order just above System, System pinned last. */
  groups: RenderGroup[];
  /** shared-with-me (foreign) sessions, owner-major then name. */
  foreign: Session[];
}

/**
 * Every own session on screen, by name.
 *
 * A card dragged into another group is drawn by that group before the layout
 * has moved it, so the row it needs is still filed under the group it came
 * from and has to be findable from anywhere.
 */
export function sessionsByName(model: SidebarModel): Map<string, Session> {
  const out = new Map<string, Session>();
  for (const g of model.groups) for (const s of g.sessions) out.set(s.name, s);
  return out;
}

function clamp(n: number, lo: number, hi: number): number {
  return Math.max(lo, Math.min(n, hi));
}

/** Is this session owned by `me` (own sessions carry owner=me; missing = own). */
export function isOwn(s: Session, me: string): boolean {
  return !s.owner || s.owner === me;
}

/**
 * The ordered group sequence as tokens: "p:<projectName>" per project, "u" for
 * the ungrouped sentinel inserted at ungroupedIndex, and "s" for System pinned
 * at the end. Used for reordering.
 *
 * System is PINNED rather than placed: the layout has no slot for it, nothing
 * the user does moves it, and it exists here only so deriveSidebar has one
 * place that decides where it renders. `applySeqTokens` drops the token again,
 * which is safe precisely because this function puts it back — and is why
 * `reorderGroups` refuses to move it or to move anything onto its index: a
 * splice that round-trips through the layout would return the same document and
 * read as a click that did nothing.
 */
export function groupSeqTokens(layout: Layout): string[] {
  const n = layout.projects.length;
  const ui = clamp(layout.ungroupedIndex ?? 0, 0, n);
  const seq: string[] = [];
  for (let i = 0; i <= n; i++) {
    if (i === ui) seq.push("u");
    if (i < n) seq.push("p:" + layout.projects[i]!.name);
  }
  seq.push(SYSTEM_TOKEN);
  return seq;
}

/** The token a rendered group occupies in the sequence above. */
export function groupToken(g: RenderGroup): string {
  if (g.kind === "ungrouped") return "u";
  if (g.kind === "system") return SYSTEM_TOKEN;
  if (g.kind === "caller") return "c:" + (g.caller ?? "");
  return "p:" + g.name;
}

/**
 * Did a Caller make this session? tmux-api answers that as `caller`
 * (sessionio.CallerOf, read with its reserved name prefixes), so this reads the
 * field rather than judging the origin a second time. A session stamped `user`
 * is a person's whatever else it carries, which is what a rescue leaves behind.
 */
export function isCallerSession(s: Session): boolean {
  return !!s.caller && s.origin !== ORIGIN_USER;
}

/**
 * Is this session one the lobby's own create path did NOT make, and no Caller
 * made either?
 *
 * Only `user` is a person's session, and a Caller's has a group of its own.
 * `test` is a harness (qa-harness, qa_driver), and an absent origin is anything
 * else that reached the tmux server without saying who it was — three of the
 * four tooling sessions measured on 2026-09-06 looked exactly like that.
 *
 * The reserved-prefix half of the rule (`reservedName` over "qa-", "tlp-t" and
 * the pool prefix) is the SERVER's, and it is already baked into
 * the origin that arrives here. Repeating it client-side would only give the
 * two copies a chance to disagree — and would drag a rescued `qa-` session back
 * into System the moment somebody dragged it out.
 */
export function isSystemSession(s: Session): boolean {
  return s.origin !== ORIGIN_USER && !isCallerSession(s);
}

/**
 * The notification system's view of one session (notify/notifications.ts): the
 * fields the tab title, the badges and the foreground banner read, and `quiet`
 * for a session that raises no OS notification. That is a Caller's or System's,
 * the same rule as the push sender (tmux-api isUserSession). Measured live on
 * 2026-10-02: an open tab raised a banner for a turn Muse's session finished.
 */
export function notifySnapshotOf(s: Session): TitleSession {
  return {
    name: s.name,
    // tmux's session id, so the visit store survives a rename made anywhere.
    id: s.id,
    // The tab title and the OS notification body speak in titles like every
    // other surface; the name still identifies the session underneath.
    title: s.title,
    state: s.state,
    pane_current_command: s.pane_current_command,
    // Which harness, so a page-fired banner names pi as pi.
    tool: s.tool,
    // Only set for a session shared with you. The badge leaves those out.
    owner: s.owner,
    // A T3 thread is quiet too: lobby notifications are for tmux sessions
    // (ADR-0046 decision 14), and T3 notifies about its own threads.
    quiet: isCallerSession(s) || isSystemSession(s) || isT3Session(s),
    ...(isT3Session(s) ? { t3: true } : {}),
  };
}

/**
 * Does this group render? Projects always do (so they can be seen and dropped
 * into); the synthesised groups — the Ungrouped sentinel, the Caller groups and
 * System — hide while empty. The sidebar's filter and the move-up/down bounds read this one
 * predicate deliberately — measuring the menu in token space while the user
 * reads visible space is what made an edge group's Move item enabled and its
 * first click a no-op.
 */
export function isGroupVisible(g: RenderGroup): boolean {
  return g.kind === "project" || g.sessions.length > 0;
}

/**
 * The group sequence as the REORDER CONTROLS see it: tokens minus the hidden
 * sentinel, and minus System and the Caller groups.
 *
 * System is on screen when it has members, so this is not quite "what the user
 * sees" any more — it is what a Move item may step onto, which is the only
 * thing the callers ask it. System is pinned to the end and the layout cannot
 * record a position for it, so counting it here would hand the last project a
 * neighbour that no reorder can honour: the item comes up enabled, the click
 * writes a layout identical to the one it started from, and the group has not
 * moved. That is the same failure the empty sentinel used to cause, arriving by
 * a different route. The Caller groups are pinned the same way and left out for
 * the same reason.
 */
export function visibleGroupSeqTokens(model: SidebarModel): string[] {
  return model.groups.filter((g) => !isOriginGroup(g) && isGroupVisible(g)).map(groupToken);
}

/** Rebuild {projects order, ungroupedIndex} from a reordered token sequence. */
function applySeqTokens(layout: Layout, tokens: string[]): Layout {
  const byName = new Map(layout.projects.map((p) => [p.name, p]));
  const projects: LayoutProject[] = [];
  let ungroupedIndex = tokens.length - 1;
  tokens.forEach((t, i) => {
    if (t === "u") ungroupedIndex = projects.length;
    else {
      const p = byName.get(t.slice(2));
      if (p) projects.push(p);
    }
    void i;
  });
  return { ...layout, projects, ungroupedIndex: clamp(ungroupedIndex, 0, projects.length) };
}

/** Derive the sidebar render model from the layout + live sessions. */
export function deriveSidebar(layout: Layout, sessions: Session[], me: string): SidebarModel {
  const own = sessions.filter((s) => isOwn(s, me));
  const foreign = sessions.filter((s) => !isOwn(s, me));
  const dockName = layout.dock?.session;
  const ownByName = new Map(
    own.filter((s) => s.name !== dockName).map((s) => [s.name, s] as const),
  );
  const referenced = new Set<string>();

  const resolve = (names: string[]): Session[] => {
    const out: Session[] = [];
    for (const name of names) {
      const s = ownByName.get(name);
      if (s && !referenced.has(name)) {
        referenced.add(name);
        out.push(s);
      }
    }
    return out;
  };

  // A harness drives the ordinary create flow (that is the whole point of
  // qa-harness), so a system session is filed in the layout exactly like a
  // person's before its origin is overwritten to `test` a moment later. It
  // lands in Ungrouped, or in whichever project was selected when New session
  // was pressed. Reading either entry as a placement would leave the fleet
  // sitting in the main list, which is the thing this group exists to stop.
  // The rescue needs no layout entry to survive: adoptSystemSession stamps the
  // session `user` before anything is written.
  // A Caller's session is filed the same way into its Caller's group, for the
  // same reason: agent-api's sessions never pass through the layout at all,
  // but a rescued one that is restamped later must not be read back by a
  // stale entry either.
  const systemMembers: Session[] = [];
  const callerMembers = new Map<string, Session[]>();
  const ungroupedMembers: Session[] = [];
  /** The origin group a session belongs in, or undefined for a person's. */
  const originBucket = (s: Session): Session[] | undefined => {
    if (isCallerSession(s)) {
      const caller = s.caller!;
      let list = callerMembers.get(caller);
      if (!list) callerMembers.set(caller, (list = []));
      return list;
    }
    return isSystemSession(s) ? systemMembers : undefined;
  };

  // Resolve project members first so referenced is populated before ungrouped
  // sweeps up the leftovers.
  const projectMembers = new Map<string, Session[]>();
  for (const p of layout.projects) {
    const members: Session[] = [];
    for (const s of resolve(p.sessions)) (originBucket(s) ?? members).push(s);
    projectMembers.set(p.name, members);
  }

  for (const s of resolve(layout.ungrouped)) {
    (originBucket(s) ?? ungroupedMembers).push(s);
  }
  // Live own sessions referenced by no group, in a stable order (creation time
  // asc, then name) so the sidebar doesn't jitter.
  const leftovers = [...ownByName.values()]
    .filter((s) => !referenced.has(s.name))
    .sort((a, b) => a.created - b.created || a.name.localeCompare(b.name));
  // A leftover that names a project of its own goes there rather than to
  // Ungrouped. tmux-api stamps `project` on the session record; the layout is
  // the arrangement the user made of it, so the layout wins wherever it has an
  // opinion — but a session it has never placed used to fall through to
  // Ungrouped even while the project it named sat beside it reading 0.
  //
  // A system or Caller leftover goes to its origin group ahead of both, its own
  // `project` included: that field is where tmux-api found the session, not
  // somewhere anybody put it, so a harness run started inside a project
  // directory would otherwise deal its sessions straight into that project.
  for (const s of leftovers) {
    const bucket = originBucket(s);
    if (bucket) {
      bucket.push(s);
      continue;
    }
    const claimed = s.project ? projectMembers.get(s.project) : undefined;
    (claimed ?? ungroupedMembers).push(s);
  }

  const groups: RenderGroup[] = [];
  for (const t of groupSeqTokens(layout)) {
    if (t === "u") {
      groups.push({ kind: "ungrouped", name: "", sessions: ungroupedMembers });
    } else if (t === SYSTEM_TOKEN) {
      // The Caller groups ride System's pinned slot rather than holding tokens
      // of their own: the layout cannot place them either, and a Caller with
      // nothing live has no group to place.
      for (const caller of [...callerMembers.keys()].sort()) {
        groups.push({
          kind: "caller",
          name: callerGroupName(caller),
          caller,
          sessions: callerMembers.get(caller)!,
        });
      }
      groups.push({ kind: "system", name: SYSTEM_GROUP_NAME, sessions: systemMembers });
    } else {
      const name = t.slice(2);
      const project = layout.projects.find((p) => p.name === name);
      groups.push({
        kind: "project",
        name,
        project,
        sessions: projectMembers.get(name) ?? [],
      });
    }
  }

  foreign.sort(
    (a, b) => (a.owner ?? "").localeCompare(b.owner ?? "") || a.name.localeCompare(b.name),
  );
  return { groups, foreign };
}

// ---- Layout transforms (whole-doc, immutable) ---------------------------

function stripEverywhere(layout: Layout, name: string): Layout {
  return {
    ...layout,
    projects: layout.projects.map((p) => ({
      ...p,
      sessions: p.sessions.filter((s) => s !== name),
    })),
    ungrouped: layout.ungrouped.filter((s) => s !== name),
  };
}

/**
 * Move `name` into `targetGroup` ("" = ungrouped) at `index` (clamped; -1 or
 * omitted appends). Removes any prior reference first so a session is listed at
 * most once (the PUT validator rejects duplicates).
 */
export function moveSession(layout: Layout, name: string, targetGroup: string, index = -1): Layout {
  const base = stripEverywhere(layout, name);
  const insert = (list: string[]): string[] => {
    const at = index < 0 || index > list.length ? list.length : index;
    return [...list.slice(0, at), name, ...list.slice(at)];
  };
  if (targetGroup === "") {
    return { ...base, ungrouped: insert(base.ungrouped) };
  }
  return {
    ...base,
    projects: base.projects.map((p) =>
      p.name === targetGroup ? { ...p, sessions: insert(p.sessions) } : p,
    ),
  };
}

/** Where a card was dropped: the card it landed on, and which side of it. */
export interface DropAnchor {
  /** name of the card the drop landed on. */
  name: string;
  side: "above" | "below";
}

/**
 * Fold the RENDERED Ungrouped order back into layout.ungrouped, appending the
 * leftovers (live own sessions referenced by no group, which deriveSidebar
 * sweeps in after layout.ungrouped) in the order they render.
 *
 * Render-order preserving by construction: the sweep puts the leftovers after
 * every resolved entry, so appending them keeps the same live sequence. This is
 * how a leftover acquires the raw position it has never had — needed before an
 * anchored insert, because an anchor with no raw index cannot be resolved.
 */
export function materializeUngrouped(layout: Layout, renderedUngrouped: string[]): Layout {
  const have = new Set(layout.ungrouped);
  const missing = renderedUngrouped.filter((n) => !have.has(n));
  if (missing.length === 0) return layout;
  return { ...layout, ungrouped: [...layout.ungrouped, ...missing] };
}

/**
 * The same fold for ANY group ("" = ungrouped). A project has swept-in members
 * too — the sessions whose own record names it that the layout has never placed
 * — and they render in positions no raw index backs, so an anchored drop among
 * them resolves against nothing and silently appends. Same construction, same
 * guarantee: the sweep renders after every resolved entry, so appending the
 * missing names preserves the order already on screen.
 */
export function materializeGroup(layout: Layout, group: string, rendered: string[]): Layout {
  if (group === "") return materializeUngrouped(layout, rendered);
  const project = layout.projects.find((p) => p.name === group);
  if (!project) return layout;
  const have = new Set(project.sessions);
  const missing = rendered.filter((n) => !have.has(n));
  if (missing.length === 0) return layout;
  return {
    ...layout,
    projects: layout.projects.map((p) =>
      p.name === group ? { ...p, sessions: [...p.sessions, ...missing] } : p,
    ),
  };
}

/**
 * Move `name` into `targetGroup` ("" = ungrouped) immediately above/below the
 * card it was dropped on.
 *
 * The rendered order and the raw layout arrays deliberately diverge (see the
 * header): dead refs are filtered OUT of the render and leftovers swept IN, so a
 * rendered index is not a layout index and splicing by one silently corrupts the
 * other. Resolving the anchor here, against the raw list the splice targets,
 * is what keeps a drop landing where the indicator promised. An anchor that is
 * not in the target list appends.
 */
export function moveSessionToAnchor(
  layout: Layout,
  name: string,
  targetGroup: string,
  anchor: DropAnchor,
): Layout {
  const list =
    targetGroup === ""
      ? layout.ungrouped
      : (layout.projects.find((p) => p.name === targetGroup)?.sessions ?? []);
  // moveSession strips `name` before splicing, so the anchor's index has to be
  // read from the list in that same post-strip shape.
  const at = list.filter((s) => s !== name).indexOf(anchor.name);
  if (at < 0) return moveSession(layout, name, targetGroup);
  return moveSession(layout, name, targetGroup, anchor.side === "below" ? at + 1 : at);
}

/**
 * Reorder the group sequence by moving the token at fromSeq to toSeq.
 *
 * The last token is System, which is pinned there and which the layout has no
 * field for. Both ends of the move stop short of it: taking it is refused, and
 * a drop past the last real slot lands on that slot instead of on System's. Let
 * either through and the splice round-trips — applySeqTokens drops the token,
 * groupSeqTokens re-appends it — so the caller writes a layout byte-identical
 * to the one it read and the user watches a drag snap back.
 */
export function reorderGroups(layout: Layout, fromSeq: number, toSeq: number): Layout {
  const tokens = groupSeqTokens(layout);
  const pinned = tokens.length - 1;
  if (fromSeq < 0 || fromSeq >= pinned) return layout;
  const to = clamp(toSeq, 0, pinned - 1);
  const [moved] = tokens.splice(fromSeq, 1);
  tokens.splice(to, 0, moved!);
  return applySeqTokens(layout, tokens);
}

/**
 * Move a group (project name, or "" for ungrouped) up/down by one slot.
 *
 * System has no move: its name is ":system", which no project can be called, so
 * the token built here is one the sequence never holds and the lookup below
 * bails.
 */
export function moveGroup(layout: Layout, groupName: string, dir: -1 | 1): Layout {
  const tokens = groupSeqTokens(layout);
  const token = groupName === "" ? "u" : "p:" + groupName;
  const from = tokens.indexOf(token);
  if (from === -1) return layout;
  return reorderGroups(layout, from, from + dir);
}

/**
 * Add a new (empty) project directly ABOVE the Ungrouped slot. No-op if the
 * name is already taken.
 *
 * `ungroupedIndex` counts the projects that sit above the sentinel, so a
 * project appended to `projects` always landed BELOW Ungrouped — the user named
 * a project and it appeared under the loose sessions, off where they were not
 * looking. Slotting it in at the sentinel and pushing the sentinel down one
 * keeps every existing group in the order the user put it in.
 */
export function addProject(layout: Layout, name: string, dir?: string): Layout {
  if (layout.projects.some((p) => p.name === name)) return layout;
  const project: LayoutProject = { name, sessions: [] };
  if (dir) project.dir = dir;
  const at = clamp(layout.ungroupedIndex ?? 0, 0, layout.projects.length);
  return {
    ...layout,
    projects: [...layout.projects.slice(0, at), project, ...layout.projects.slice(at)],
    ungroupedIndex: at + 1,
  };
}

export function renameProject(layout: Layout, oldName: string, newName: string): Layout {
  if (oldName === newName) return layout;
  if (layout.projects.some((p) => p.name === newName)) return layout;
  return {
    ...layout,
    projects: layout.projects.map((p) => (p.name === oldName ? { ...p, name: newName } : p)),
  };
}

/** Delete a project: its sessions fall back to Ungrouped; slot is removed. */
export function deleteProject(layout: Layout, name: string): Layout {
  const idx = layout.projects.findIndex((p) => p.name === name);
  if (idx === -1) return layout;
  const doomed = layout.projects[idx]!;
  const projects = layout.projects.filter((p) => p.name !== name);
  // Ungrouped slot shifts left if it sat after the removed project.
  let ungroupedIndex = layout.ungroupedIndex;
  if (ungroupedIndex > idx) ungroupedIndex -= 1;
  return {
    ...layout,
    projects,
    ungrouped: [...layout.ungrouped, ...doomed.sessions],
    ungroupedIndex: clamp(ungroupedIndex, 0, projects.length),
  };
}

/**
 * File a freshly created session in a group ("" = ungrouped), at the FRONT.
 *
 * The front, because under the `manual` ordering the layout array is what the
 * sidebar renders. Nothing sorts it there, so the layout is the only place
 * "newest first" can be written down in a form that survives a reload.
 * Appending filed a session you started ten seconds ago at the bottom of its
 * project, under everything you had already finished with.
 *
 * Projects and Ungrouped take the same rule, so there is no branch here and no
 * group where a create behaves differently.
 *
 * Leaving the append and sorting by `session.created` instead does not cover
 * it. That field is the tmux session's creation time, and a create that claims
 * a pre-warmed pool slot renames a session that already exists rather than
 * starting one, so the stamp it reports is the SLOT's age
 * (tmux-api/autotitle.go:77-84). The same change stamps `@tl_created` at claim
 * time to fix that field for the two time orderings, but under `manual`
 * nothing is sorted at all, so the layout write is what makes it right there.
 *
 * moveSession strips any prior reference before it inserts, so a name is
 * listed at most once. That is not repeated here.
 */
export function addSessionToGroup(layout: Layout, name: string, group: string): Layout {
  return moveSession(layout, name, group, 0);
}

export function removeSessionFromLayout(layout: Layout, name: string): Layout {
  return stripEverywhere(layout, name);
}

/**
 * The same layout with one session renamed in place, wherever it is listed.
 *
 * tmux-api renames the session in its own copy (rename_cascade.go). This is
 * the browser's copy, which a create has just written and which ignores the
 * server's for LAYOUT_GRACE_MS, so a rename landing inside that window would
 * otherwise leave the new name unlisted and file it at the bottom of its group.
 */
export function renameSessionInLayout(layout: Layout, was: string, now: string): Layout {
  if (was === now) return layout;
  // As tmux-api's own rename does (layout.go renameSession): an entry already
  // under the new name belongs to a dead session, since tmux refuses a rename
  // onto a live one, so it goes and the renamed session keeps its place.
  // Only when the rename lands here at all.
  const renaming =
    layout.ungrouped.includes(was) || layout.projects.some((p) => p.sessions.includes(was));
  const swap = (names: string[]) =>
    names.includes(was) || (renaming && names.includes(now))
      ? names.flatMap((n) => (n === was ? [now] : renaming && n === now ? [] : [n]))
      : names;
  const projects = layout.projects.map((p) => {
    const sessions = swap(p.sessions);
    return sessions === p.sessions ? p : { ...p, sessions };
  });
  const ungrouped = swap(layout.ungrouped);
  const dock = layout.dock?.session === was ? { ...layout.dock, session: now } : layout.dock;
  const same =
    ungrouped === layout.ungrouped &&
    dock === layout.dock &&
    projects.every((p, i) => p === layout.projects[i]);
  if (same) return layout;
  return { ...layout, projects, ungrouped, ...(dock ? { dock } : null) };
}

function sameList(a: string[], b: string[]): boolean {
  return a.length === b.length && a.every((v, i) => v === b[i]);
}

/**
 * Structural equality for two layouts.
 *
 * Every poll re-parses GET /api/layout into a FRESH object, so reference
 * equality says "changed" on data that is byte-identical — and the sidebar's
 * <For> (reference-keyed) then tears down and re-creates every group. This is
 * the layout signal's `equals`, so an unchanged document is a no-op.
 */
export function sameLayout(a: Layout, b: Layout): boolean {
  if (a === b) return true;
  if (a.version !== b.version || a.ungroupedIndex !== b.ungroupedIndex) return false;
  if (!sameList(a.ungrouped, b.ungrouped)) return false;
  if (a.projects.length !== b.projects.length) return false;
  for (let i = 0; i < a.projects.length; i++) {
    const p = a.projects[i]!;
    const q = b.projects[i]!;
    if (p.name !== q.name || (p.dir ?? "") !== (q.dir ?? "")) return false;
    if (!sameList(p.sessions, q.sessions)) return false;
  }
  const ad = a.dock;
  const bd = b.dock;
  if (!ad !== !bd) return false;
  if (ad && bd) {
    if (
      ad.session !== bd.session ||
      ad.visible !== bd.visible ||
      (ad.dir ?? "") !== (bd.dir ?? "")
    ) {
      return false;
    }
  }
  return true;
}

function sameSessions(a: Session[], b: Session[]): boolean {
  return a.length === b.length && a.every((s, i) => s === b[i]);
}

/** Same group, member for member — including the project fields the header reads. */
function sameGroup(a: RenderGroup, b: RenderGroup): boolean {
  return (
    a.kind === b.kind &&
    a.name === b.name &&
    (a.project?.dir ?? "") === (b.project?.dir ?? "") &&
    sameSessions(a.sessions, b.sessions)
  );
}

/**
 * Re-use the PREVIOUS render model's objects wherever the freshly-derived one
 * says exactly the same thing.
 *
 * deriveSidebar allocates a new SidebarModel — and a new RenderGroup per group —
 * on every recompute, and the sidebar's <For> keys on reference: without this,
 * every recompute tore down and re-created every group and card node. It did not
 * take a real change to trigger one. /sessions spans OS users, so the same
 * sessions come back in a different ORDER; any session appearing or dying
 * anywhere (someone else's included) shifts the array; and each of those makes
 * the memo re-run. The user paid for it with an open menu, a half-typed name, a
 * drag, or the second click of a double-click landing on a node that no longer
 * existed.
 *
 * Session objects are NOT compared field by field: the store reconciles them by
 * name, so an unchanged session keeps its identity and a changed one updates in
 * place through the same proxy — which is exactly the granular repaint we want
 * (a moving timer must not cost a new DOM node either).
 */
export function stabilizeModel(prev: SidebarModel | undefined, next: SidebarModel): SidebarModel {
  if (!prev) return next;
  const groups =
    prev.groups.length === next.groups.length
      ? next.groups.map((g, i) => (sameGroup(prev.groups[i]!, g) ? prev.groups[i]! : g))
      : next.groups;
  const foreign = sameSessions(prev.foreign, next.foreign) ? prev.foreign : next.foreign;
  const groupsUnchanged =
    groups.length === prev.groups.length && groups.every((g, i) => g === prev.groups[i]);
  if (groupsUnchanged && foreign === prev.foreign) return prev;
  return { groups, foreign };
}

// ---- Display helpers -----------------------------------------------------

/**
 * How long ago, in the words a person would use.
 *
 * The ONE ladder. Three surfaces used to word the same interval three ways —
 * the sidebar floored, the restore picker rounded, and the Settings network
 * panel said "5 min ago" and had no day unit at all, so a check made yesterday
 * read "31h ago". A person moving between them was reading different numbers
 * for the same moment.
 *
 * Every unit floors, and the age floors at zero. Rounding up reads as older
 * than the thing is: 36 hours became "2d ago" for a snapshot taken yesterday
 * afternoon, and anything under half a minute became "0m ago". The zero floor
 * is a clock-skew guard — an age is measured between a timestamp from the
 * server's clock and a `now` from the viewer's, so a viewer whose clock trails
 * puts fresh events in its own future and would otherwise render "-239s ago".
 */
export function agoLabel(elapsedMs: number): string {
  const diff = Math.max(0, Math.floor(elapsedMs / 1000));
  if (diff < 60) return diff + "s ago";
  if (diff < 3600) return Math.floor(diff / 60) + "m ago";
  if (diff < 86400) return Math.floor(diff / 3600) + "h ago";
  return Math.floor(diff / 86400) + "d ago";
}

/**
 * A session card's last-activity cell. Ported from the vanilla app
 * (frontend/index.html relativeTime). `!epochSec` stays a blank cell — that is
 * the no-timestamp case, not age 0.
 */
export function relativeTime(epochSec: number): string {
  if (!epochSec) return "";
  return agoLabel(Date.now() - epochSec * 1000);
}

/** m:ss (or h:mm:ss) elapsed for the running-session working timer. */
export function formatWorking(ms: number): string {
  const total = Math.max(0, Math.floor(ms / 1000));
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  const pad = (n: number) => String(n).padStart(2, "0");
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${m}:${pad(s)}`;
}

/**
 * THE COLOURS A WORKSPACE CAN BE, as `oklch` hue angles.
 *
 * Six, far enough apart to be told apart at a glance, and the gap between the
 * last and the first is where they are NOT: 310 back round to 35 skips the red
 * band, because every theme spends red on --danger and a row outlined in it
 * reads as a warning rather than as a group. Evenly spacing six around the
 * whole circle would have put one squarely there, which is why this is a list
 * rather than an arithmetic step.
 *
 * The count is a ceiling on how many groups can be told apart, not on how many
 * can exist: a seventh workspace reuses a colour, which reads as "two groups
 * that happen to look alike" — the same thing a person already lives with when
 * two sessions share a first word. Realistically nobody has six. A workspace is
 * made by the first split and ended by closing back to a single tile, and a
 * session belongs to at most one, so the count is bounded by how many things
 * somebody watches at once.
 */
export const WORKSPACE_HUE_ANGLES: readonly number[] = [45, 90, 150, 200, 260, 310];

/** How many colours there are to go round. */
export const WORKSPACE_HUES = WORKSPACE_HUE_ANGLES.length;

/**
 * The hue this workspace paints its sidebar rows with.
 *
 * BY ID, NOT BY POSITION. The id is minted server-side and never moves, so a
 * workspace keeps its colour across reloads, across devices and across another
 * workspace being closed — position in the membership document does none of
 * that, and a group changing colour because a different group went away is
 * exactly the kind of thing that makes a colour code untrustworthy.
 *
 * FNV-1a, which is here for determinism rather than for distribution: any hash
 * would do, and this one is four lines with no dependency. `>>> 0` after each
 * step keeps it in an unsigned 32-bit lane, because `Math.imul` returns a
 * signed result and a negative modulo would land outside the list.
 */
export function workspaceHue(id: string): number {
  let h = 0x811c9dc5;
  for (let i = 0; i < id.length; i++) {
    h = Math.imul(h ^ id.charCodeAt(i), 0x01000193) >>> 0;
  }
  return WORKSPACE_HUE_ANGLES[h % WORKSPACE_HUES]!;
}

/** The words for who a shared session of yours is shared with, for the row's
 *  chip tooltip and its screen-reader label. */
export function sharedTitle(guests: readonly SessionGuest[]): string {
  const each = guests.map((g) => `${g.name} (${g.mode === "rw" ? "drive" : "watch"})`);
  return `Shared with ${each.join(", ")}`;
}

/** The row's chip: the first guest, and how many more. */
export function sharedChip(guests: readonly SessionGuest[]): string {
  if (guests.length === 0) return "";
  return guests.length === 1 ? guests[0]!.name : `${guests[0]!.name} +${guests.length - 1}`;
}

/**
 * Human phrase for a session's Claude state (tooltip / a11y).
 *
 * `unseen` gets its own wording rather than a second attribute, so the one
 * distinction the app-icon badge counts reaches a tooltip and a screen reader
 * as words. A colour and an opacity carry it for everyone else, and neither
 * survives being read aloud.
 */
export function stateLabel(state: string | undefined, unseen = false, bg?: BackgroundWork): string {
  switch (state) {
    case "running": {
      const what = backgroundLabel(bg);
      return what ? `Working · ${what}` : "Working";
    }
    case "awaiting":
      return "Awaiting input";
    case "done":
      return unseen ? "Done, not seen yet" : "Done";
    case SUSPENDED:
      // The affordance is in the words because the dot is a colour and the row
      // is a dimming, and neither reaches a screen reader. Clicking is the ONLY
      // way back — there is no resume button to describe instead.
      return "Suspended, click to resume";
    default:
      return "";
  }
}

/**
 * What a session is still waiting on, in words: "2 agents", "1 workflow",
 * "2 agents, 1 workflow". Empty when it is waiting on nothing.
 *
 * Named by kind rather than totalled because the two are not comparable waits
 * — a subagent is usually a minute or two, a workflow can be half an hour —
 * and knowing which one is running is what tells a reader whether to wait or go
 * and do something else.
 *
 * A background command is not one of them, and does not hold a session at
 * running either (2026-09-20). See `BackgroundWork`.
 */
export function backgroundLabel(bg: BackgroundWork | undefined): string {
  if (!bg) return "";
  const parts: string[] = [];
  const add = (n: number | undefined, one: string, many: string) => {
    if (n && n > 0) parts.push(`${n} ${n === 1 ? one : many}`);
  };
  add(bg.agents, "agent", "agents");
  add(bg.workflows, "workflow", "workflows");
  return parts.join(", ");
}

export interface StateCounts {
  running: number;
  awaiting: number;
  done: number;
  /** Of the running ones, how many are held there by background work rather
   *  than by a turn in flight. A subset of `running`, never a fourth state. */
  background: number;
}

/** Count Claude states across a group (collapsed-header chips). */
export function countStates(sessions: Session[]): StateCounts {
  const c: StateCounts = { running: 0, awaiting: 0, done: 0, background: 0 };
  for (const s of sessions) {
    if (s.state === "running") c.running++;
    else if (s.state === "awaiting") c.awaiting++;
    else if (s.state === "done") c.done++;
    if (backgroundLabel(s.bg)) c.background++;
  }
  return c;
}

/**
 * Is a session bar — and with it the connection badge it carries — on screen?
 *
 * The sidebar's own badge reads this and stands down when it is true, so the
 * two are never up together. They are scoped differently (the sidebar cannot
 * honestly report a terminal), which meant a dropped socket showed amber in the
 * session bar and green in the sidebar header at the same time: each correct on
 * its own, together a contradiction (Viktor, 2026-09-02).
 *
 * The condition is the one SessionView is handed as `visible`: a session
 * selected, and on a phone the session side of the flip showing rather than the
 * list.
 */
export function sessionBarOnScreen(o: {
  selected: boolean;
  /** phone layout: the sidebar and the session are alternate screens. */
  flip: boolean;
  /** phone layout only: the list is collapsed away, so the session is showing. */
  collapsed: boolean;
}): boolean {
  return o.selected && (!o.flip || o.collapsed);
}

/**
 * Which pane the app opens on: true = the content pane, false = the list.
 *
 * A phone shows one view at a time, and `collapsed` is that choice rather than
 * a width. It now opens on the content pane either way — the terminal when the
 * URL names a session, the new-session composer when it does not — so a fresh
 * phone opens ready to type rather than on a list of what already exists. The
 * list is one control away in the composer's header.
 *
 * `hasSelection` is deliberately ignored on a phone. It used to decide: with no
 * session in the URL the phone landed on the list, because the alternative was
 * a blank terminal pane whose only exit was the back control. The composer is a
 * screen with somewhere to go, so that reason is gone.
 *
 * The saved collapse is honoured only off a phone, where it means what it was
 * written to mean: a width preference for a device with room for both panes.
 *
 * One exception on a phone: a tab that went back to the list with the header's
 * back button, and opened nothing since, reopens on the list. The back button
 * takes the session's hash away, so without this a reload landed on the
 * composer, and before the hash went it reopened the session.
 */
export function opensOnContent(o: {
  flip: boolean;
  hasSelection: boolean;
  savedCollapse: boolean;
  /** phone only: this tab went back to the list with the header's back
   *  button and has opened nothing since. A reload lands there again. */
  backedOut?: boolean;
}): boolean {
  if (o.flip) return o.hasSelection || !o.backedOut;
  return o.savedCollapse;
}

/**
 * What the home screen says when a link named a session that is gone. A
 * shared session can also be unshared, and the guest cannot tell the two
 * apart, so its line names both.
 */
export function missingLinkText(gone: { name: string; owner?: string }, me: string): string {
  return gone.owner && gone.owner !== me
    ? `${gone.owner}'s session no longer exists, or is no longer shared with you.`
    : "That session no longer exists.";
}
