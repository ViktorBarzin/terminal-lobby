/**
 * The lobby's half of the agent inbox (specs/001-agent-inbox, User Story 8):
 * tmux-api's /api/sessions/inbox/* routes, which reach agent-api's inbox socket
 * as the signed-in person, or as the person an admin acts as
 * (`lobby.as-the-person`). Built through `apiUrl` like every lobby call, so the
 * tab's `?as=` rides along.
 *
 * The browser never names a sender, a reader or a tool: tmux-api sets
 * `tool: "lobby"` on read and reply, and `person: true` on reply
 * (`lobby.reply-as-person`). A refusal comes back as agent-api's own
 * `{"error","message"}` and is raised as an {@link InboxError} carrying both.
 *
 * Every answer is parsed here, at the boundary, so nothing past this module
 * handles an unchecked shape.
 */
import { apiUrl, promptUrl } from "./config";
import { fetchWithDeadline } from "./http";
import type { ModelHarness } from "./models";

/** One message as `list` summarises it: the first line only, never the text. */
export interface InboxListMessage {
  id: number;
  sender: string;
  created_at: string;
  read_at: string | null;
  first_line: string;
}

/** One conversation in `list`, with its latest messages oldest first. */
export interface InboxConversation {
  id: number;
  with: string;
  with_display: string;
  topic: string;
  unread: number;
  total: number;
  messages: InboxListMessage[];
}

export interface InboxList {
  conversations: InboxConversation[];
  more: number;
}

/** A file on a read message. The panel shows names and sizes only; tmux-api
 *  sends no bytes, and any that came would be dropped here. */
export interface InboxFile {
  name: string;
  size: number;
  expired: boolean;
}

export interface InboxReadState {
  at: string;
  tool: string;
  session: string;
  first: boolean;
}

/** One whole message as `read` returns it. */
export interface InboxMessage {
  id: number;
  conversation: number;
  topic: string;
  sender: string;
  sender_display: string;
  recipient: string;
  hop: number;
  by_person: boolean;
  created_at: string;
  body: string;
  read: InboxReadState | null;
  files: InboxFile[];
}

export interface InboxRead {
  messages: InboxMessage[];
  more: number;
}

export interface InboxReplyResult {
  conversation: number;
  message: number;
  hop: number;
  with_display: string;
}

/** A refusal from the inbox, or a transport failure on the way to it. */
export class InboxError extends Error {
  constructor(
    readonly code: string,
    message: string,
    readonly status: number,
  ) {
    super(message);
    this.name = "InboxError";
  }
}

/** How a hand-off prompt goes into a terminal session. */
export interface PromptSessionOptions {
  /** The session's harness. session-events reads an absent tool as Claude and
   *  sends through Claude's mod, which codex and pi do not have. */
  tool: ModelHarness;
  /** Hold the prompt until the session's input line is drawn: set for a
   *  session the panel has just woken (store/wake-send.ts says why). */
  awaitReady: boolean;
}

/** Everything the panel does with the inbox; a seam tests replace. */
export interface InboxApi {
  unread(): Promise<number>;
  /** `unread` lists only conversations with unread messages, each carrying
   *  its latest 5 of THOSE. */
  list(limit: number, unread?: boolean): Promise<InboxList>;
  /** The named messages, plus every message still unread in their
   *  conversations: tmux-api reads those too. Files carry no bytes. */
  read(ids: readonly number[]): Promise<InboxRead>;
  reply(message: number, text: string): Promise<InboxReplyResult>;
  handoffPrompt(message: number): Promise<string>;
  handoffToThread(message: number, thread: string): Promise<void>;
  /** Type the hand-off prompt into a terminal session's agent, the way the
   *  composer sends a prompt (session-events POST /prompt/{session}). */
  promptSession(session: string, text: string, opts: PromptSessionOptions): Promise<void>;
}

// ---- parsing ---------------------------------------------------------------

type Obj = Record<string, unknown>;

function isObj(v: unknown): v is Obj {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function bad(what: string): never {
  throw new InboxError("bad_response", `The inbox answered with an unreadable ${what}.`, 0);
}

function num(o: Obj, k: string): number {
  const v = o[k];
  return typeof v === "number" && Number.isFinite(v) ? v : 0;
}

function str(o: Obj, k: string): string {
  const v = o[k];
  return typeof v === "string" ? v : "";
}

function list<T>(v: unknown, each: (o: Obj) => T): T[] {
  return Array.isArray(v) ? v.filter(isObj).map(each) : [];
}

function parseListMessage(o: Obj): InboxListMessage {
  const readAt = o.read_at;
  return {
    id: num(o, "id"),
    sender: str(o, "sender"),
    created_at: str(o, "created_at"),
    read_at: typeof readAt === "string" ? readAt : null,
    first_line: str(o, "first_line"),
  };
}

function parseConversation(o: Obj): InboxConversation {
  return {
    id: num(o, "id"),
    with: str(o, "with"),
    with_display: str(o, "with_display"),
    topic: str(o, "topic"),
    unread: num(o, "unread"),
    total: num(o, "total"),
    messages: list(o.messages, parseListMessage),
  };
}

function parseMessage(o: Obj): InboxMessage {
  const r = o.read;
  return {
    id: num(o, "id"),
    conversation: num(o, "conversation"),
    topic: str(o, "topic"),
    sender: str(o, "sender"),
    sender_display: str(o, "sender_display"),
    recipient: str(o, "recipient"),
    hop: num(o, "hop"),
    by_person: o.by_person === true,
    created_at: str(o, "created_at"),
    body: str(o, "body"),
    read: isObj(r)
      ? {
          at: str(r, "at"),
          tool: str(r, "tool"),
          session: str(r, "session"),
          first: r.first === true,
        }
      : null,
    files: list(o.files, (f) => ({
      name: str(f, "name"),
      size: num(f, "size"),
      expired: f.expired === true,
    })),
  };
}

// ---- transport -------------------------------------------------------------

/** The refusal in a failed answer, as an InboxError. */
async function refusal(res: Response): Promise<InboxError> {
  let body: unknown = null;
  try {
    body = await res.json();
  } catch {
    /* not JSON */
  }
  if (isObj(body) && typeof body.error === "string") {
    return new InboxError(body.error, str(body, "message") || body.error, res.status);
  }
  return new InboxError(`http_${res.status}`, `The inbox answered HTTP ${res.status}.`, res.status);
}

async function call(path: string, init?: RequestInit): Promise<Obj> {
  let res: Response;
  try {
    res = await fetchWithDeadline(apiUrl(`/inbox/${path}`), { cache: "no-store", ...init });
  } catch {
    throw new InboxError("unreachable", "The lobby could not reach the inbox.", 0);
  }
  if (!res.ok) throw await refusal(res);
  let body: unknown;
  try {
    body = await res.json();
  } catch {
    return bad("answer");
  }
  return isObj(body) ? body : bad("answer");
}

const post = (body: unknown): RequestInit => ({
  method: "POST",
  headers: { "Content-Type": "application/json" },
  body: JSON.stringify(body),
});

/** How many times a woken session's prompt is tried while it answers 503. */
const READY_TRIES = 3;

/** The prompt guard's reason in a 409 (session-events refusal.go), or "". */
async function promptRefusal(res: Response): Promise<string> {
  if (res.status !== 409) return "";
  try {
    const body: unknown = await res.json();
    return isObj(body) ? str(body, "reason") : "";
  } catch {
    return "";
  }
}

/** What a refused hand-off tells the person, by the guard's reason. */
function refusalText(reason: string, status: number): string {
  switch (reason) {
    case "plan-open":
    case "permission-open":
    case "question-open":
    case "dialog-open":
      return "That session is waiting on a dialog. Answer it, then pass the message again.";
    case "menu-open":
      return "That session is showing a menu. Answer it in the Terminal, then pass the message again.";
    case "trust-open":
      return "That session is asking whether to trust its folder. Answer it in the Terminal, then pass the message again.";
    default:
      return status === 503
        ? "That session is not ready for input. Open it, then pass the message again."
        : `That session did not take the prompt (HTTP ${status}).`;
  }
}

export const inboxApi: InboxApi = {
  async unread() {
    return num(await call("unread"), "unread");
  },
  async list(limit, unread) {
    const o = await call(`list?limit=${limit}${unread ? "&unread=1" : ""}`);
    return { conversations: list(o.conversations, parseConversation), more: num(o, "more") };
  },
  async read(ids) {
    const o = await call("read", post({ ids }));
    return { messages: list(o.messages, parseMessage), more: num(o, "more") };
  },
  async reply(message, text) {
    const o = await call("reply", post({ message, text }));
    return {
      conversation: num(o, "conversation"),
      message: num(o, "message"),
      hop: num(o, "hop"),
      with_display: str(o, "with_display"),
    };
  },
  async handoffPrompt(message) {
    const prompt = str(await call(`handoff?message=${message}`), "prompt");
    return prompt || bad("hand-off prompt");
  },
  async handoffToThread(message, thread) {
    await call("handoff", post({ message, thread }));
  },
  async promptSession(session, text, opts) {
    const body = JSON.stringify({
      text,
      ...(opts.awaitReady ? { awaitReady: true } : {}),
      ...(opts.tool === "claude" ? {} : { tool: opts.tool }),
    });
    const send = () =>
      fetchWithDeadline(promptUrl(session), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body,
      });
    let res: Response;
    try {
      res = await send();
      // Each try is held server-side up to 4 s while a woken session starts,
      // so the tries need no gap of their own (store/session.ts READY_TRIES).
      for (let tried = 1; opts.awaitReady && res.status === 503 && tried < READY_TRIES; tried++) {
        res = await send();
      }
    } catch {
      throw new InboxError("unreachable", "The lobby could not reach that session.", 0);
    }
    if (!res.ok) {
      const reason = await promptRefusal(res);
      throw new InboxError(
        reason || `http_${res.status}`,
        refusalText(reason, res.status),
        res.status,
      );
    }
  },
};
