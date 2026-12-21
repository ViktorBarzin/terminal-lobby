import type { AttachmentKind } from "../lib/attachments";
import { lsGet, lsSet } from "../lib/storage";

/**
 * Composer drafts, per session, per browser
 * (docs/plans/2026-08-17-text-view-attachments-design.md, decision 10).
 *
 *   tl:session-drafts:v1   name → {text, attachments, at}
 *
 * Both halves of an unsent message persist: the typed text and the files it
 * carries, each with the token standing for it in that text. A phone is the
 * text view's default device and iOS evicts backgrounded tabs, so losing a
 * half-written message with a photo attached to it is exactly the case this
 * exists for.
 *
 * Per-browser and never roamed, like store/visits.ts and for the same reason —
 * an unsent draft belongs to the device it was typed on — and pruned to the live
 * session list the same way, so a killed session cannot leak an entry forever.
 *
 * Nothing here is ever load-bearing: the FILE an attachment names is already in
 * the store and listed in the 🖼 gallery, so a lost draft costs the reference,
 * never the upload.
 */

export const DRAFTS_KEY = "tl:session-drafts:v1";

/** One attached file, as persisted. The path is what the send swaps in. */
export interface DraftAttachment {
  /** absolute path on the devvm — the store path, or wherever it came from. */
  path: string;
  /** stored basename; the chip's label is derived from it. */
  name: string;
  kind: AttachmentKind;
  /**
   * The token standing for this file in the message text — `[img]`,
   * `[file: report.pdf]` (lib/attachments.ts). Persisted beside the text so a
   * reloaded draft still knows which chip is which. Absent on a record written
   * before attachments were anchored, which `anchorRestored` gives one to.
   */
  token?: string;
  /**
   * Where the chip's thumbnail is read from, for a file no server can serve
   * yet: the new-session composer holds `File`s in memory until Enter creates
   * the session to upload them into, so its `path` names nothing (an object URL
   * from that File goes here instead).
   *
   * Never persisted in any useful sense — an object URL dies with the document,
   * `readAttachment` does not read the field back, and the composer that makes
   * them saves no attachments at all. An uploaded file leaves this absent and
   * the chip resolves its own path through `previewContentUrl`.
   */
  preview?: string;
}

export interface Draft {
  text: string;
  attachments: DraftAttachment[];
  /** epoch ms of the last write, for a future staleness rule. */
  at: number;
}

/**
 * A queued message taken out of the queue to edit (QueuedGhost, Viktor
 * 2026-10-10), as Up does in Claude Code. While the form is open the server no
 * longer holds it, so this is its only copy, and a reload must bring the form
 * back with what was typed.
 *
 *   tl:queued-edits:v1   name → {text, draft}
 */
export const QUEUED_EDITS_KEY = "tl:queued-edits:v1";

export interface QueuedEdit {
  /** The words as they were queued, which Close sends back. */
  text: string;
  /** What the form holds now. */
  draft: string;
  /** Absent while the form holds the message; `refused` or `failed` when
   *  Claude had it already, or the box never answered, and only what was
   *  typed can still be sent (OpenQueuedEdit). */
  status?: "refused" | "failed";
}

/**
 * An edit as the form shows it. The form opens before the server answers, so
 * the hold's own pointerup can focus it and iOS raises the keyboard.
 *
 *   taking    the request to take it off the queue is out; nothing sends yet
 *   ready     it is off the queue, and only this form holds it (persisted)
 *   refused   Claude had it already; only what was typed can still be sent (persisted)
 *   failed    the box did not answer, so whether it is still queued is unknown (persisted)
 */
export interface OpenQueuedEdit extends Omit<QueuedEdit, "status"> {
  status: "taking" | "ready" | "refused" | "failed";
}

/** The whole document, or {} for absent/corrupt/foreign-shaped storage. */
function readAll(key = DRAFTS_KEY): Record<string, unknown> {
  try {
    const parsed: unknown = JSON.parse(lsGet(key) ?? "null");
    return parsed && typeof parsed === "object" && !Array.isArray(parsed)
      ? (parsed as Record<string, unknown>)
      : {};
  } catch {
    return {}; // private mode / corrupt entry
  }
}

function writeAll(doc: Record<string, unknown>, key = DRAFTS_KEY): void {
  // A refused write means the draft simply does not stick.
  lsSet(key, JSON.stringify(doc));
}

/** The edit open for one session on this device, or null. An entry in a
 *  state it cannot read is dropped: read back as one the form holds, Close
 *  would send words Claude may already have. */
export function loadQueuedEdit(session: string): QueuedEdit | null {
  const rec = readAll(QUEUED_EDITS_KEY)[session];
  if (!rec || typeof rec !== "object") return null;
  const { text, draft, status } = rec as Record<string, unknown>;
  if (typeof text !== "string" || typeof draft !== "string") return null;
  if (status === undefined) return { text, draft };
  if (status === "refused" || status === "failed") return { text, draft, status };
  return null;
}

/** Persist one session's edit, or forget it on null. */
export function saveQueuedEdit(session: string, edit: QueuedEdit | null): void {
  const doc = readAll(QUEUED_EDITS_KEY);
  if (edit)
    doc[session] = {
      text: edit.text,
      draft: edit.draft,
      ...(edit.status ? { status: edit.status } : {}),
    };
  else if (session in doc) delete doc[session];
  else return;
  writeAll(doc, QUEUED_EDITS_KEY);
}

/**
 * Validate one persisted attachment. A relative path is rejected because a chip
 * that cannot be spliced into a prompt is worse than no chip: it would send text
 * Claude cannot resolve.
 */
function readAttachment(v: unknown): DraftAttachment | null {
  if (!v || typeof v !== "object") return null;
  const { path, name, kind, token } = v as Record<string, unknown>;
  if (typeof path !== "string" || !path.startsWith("/")) return null;
  if (typeof name !== "string" || !name) return null;
  if (kind !== "image" && kind !== "doc") return null;
  return typeof token === "string" && token ? { path, name, kind, token } : { path, name, kind };
}

/**
 * The saved draft for one session, or null. Anything malformed is dropped rather
 * than handed to the composer — a draft is restored into a live input, so a bad
 * record would surface as a broken field rather than an error.
 */
export function loadDraft(session: string): Draft | null {
  const rec = readAll()[session];
  if (!rec || typeof rec !== "object") return null;
  const { text, attachments, at } = rec as Record<string, unknown>;
  if (typeof text !== "string") return null;
  if (!Array.isArray(attachments)) return null;
  if (typeof at !== "number") return null;
  const clean = attachments.map(readAttachment).filter((a): a is DraftAttachment => a !== null);
  if (!text && clean.length === 0) return null;
  return { text, attachments: clean, at };
}

/** Persist one session's draft, or remove the entry when there is nothing left. */
export function saveDraft(session: string, draft: Draft): void {
  const doc = readAll();
  if (!draft.text && draft.attachments.length === 0) delete doc[session];
  else doc[session] = draft;
  writeAll(doc);
}

/**
 * The event a parked draft raises, so a field already on screen picks it up.
 *
 * `detail.session` is the draft key. PromptField restores a draft in onMount
 * and nowhere else — deliberately, so a restore cannot race the first keystroke
 * — which is right for every draft written by the field itself and wrong for
 * one written from OUTSIDE it while it is mounted.
 */
export const DRAFT_PARKED_EVENT = "tl:draft-parked";

/**
 * Park a message in a session's draft from outside its composer, and say so.
 *
 * The one caller is a first prompt that could not be delivered: by the time it
 * gives up, the new-session composer has been unmounted by the create's own
 * `select()`, and the field the person is looking at is the LIVE composer for
 * the session that was just made. Writing the draft alone would be invisible
 * there — that field mounted seconds earlier and has already read storage —
 * and worse than invisible: its persist effect writes `draft()` back on the
 * next keystroke, so one typed character would overwrite the parked message.
 */
export function parkDraft(session: string, draft: Draft): void {
  saveDraft(session, draft);
  if (typeof window === "undefined") return;
  try {
    window.dispatchEvent(new CustomEvent(DRAFT_PARKED_EVENT, { detail: { session } }));
  } catch {
    /* no CustomEvent (an ancient engine) — the draft is still on disk */
  }
}

/**
 * Add a message to the end of a session's draft from outside its composer,
 * keeping what is already there (`lobby.pass-new`). A draft that already holds
 * the exact text is left as it is, so passing the same message twice does not
 * paste its prompt twice.
 *
 * parkDraft replaces the saved draft, which is right only while the field is
 * mounted: the field still holds the old words and adds the parked text after
 * them. A field that is not on screen has nothing but storage, so a replace
 * there lost an unsent first prompt for good. This joins the new text to the
 * saved draft, and the event names the text so a mounted field adds it once.
 */
export function appendDraft(session: string, text: string): void {
  const saved = loadDraft(session);
  if (saved?.text.includes(text)) return;
  saveDraft(session, {
    text: saved?.text ? `${saved.text}\n${text}` : text,
    attachments: saved?.attachments ?? [],
    at: Date.now(),
  });
  if (typeof window === "undefined") return;
  try {
    window.dispatchEvent(
      new CustomEvent(DRAFT_PARKED_EVENT, { detail: { session, append: text } }),
    );
  } catch {
    /* no CustomEvent (an ancient engine) — the draft is still on disk */
  }
}

/** Forget one session's draft (it was sent, or deliberately cleared). */
export function clearDraft(session: string): void {
  const doc = readAll();
  if (!(session in doc)) return;
  delete doc[session];
  writeAll(doc);
}

/**
 * Move a session's unsent draft, and any queued edit, onto the name a rename
 * gave it (ADR-0022).
 *
 * A title lands seconds into the first turn, which is exactly when somebody is
 * likely to be part-way through typing the next message. The draft is keyed by
 * name, so without this the composer for the new name comes up empty and the
 * half-written message sits under a name nothing will ask for again.
 */
export function carryDraft(from: string, to: string): void {
  if (from === to) return;
  const edit = loadQueuedEdit(from);
  if (edit) {
    saveQueuedEdit(to, edit);
    saveQueuedEdit(from, null);
  }
  const draft = loadDraft(from);
  if (!draft) return;
  saveDraft(to, draft);
  clearDraft(from);
}

/**
 * Drop drafts and queued edits for sessions that no longer exist.
 *
 * An EMPTY live list is treated as "no information", not "everything died" — a
 * poll in flight or a briefly unreachable tmux would otherwise wipe every draft
 * on the device. Same guard shape store/visits.ts needs for the same reason.
 */
export function pruneDrafts(live: readonly string[]): void {
  if (live.length === 0) return;
  const keep = new Set(live);
  for (const key of [DRAFTS_KEY, QUEUED_EDITS_KEY]) {
    const doc = readAll(key);
    let changed = false;
    for (const name of Object.keys(doc)) {
      if (!keep.has(name)) {
        delete doc[name];
        changed = true;
      }
    }
    if (changed) writeAll(doc, key);
  }
}
