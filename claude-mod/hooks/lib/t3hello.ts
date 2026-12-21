// The hello of a Claude that T3 started, which tells session-events which
// transcript belongs to which T3 thread so a public link can be built from it
// (spec 002 share.t3-from-agent-files). One way: no token, no events, no
// command poll. The tmux link (lib/link.ts) never starts in such a process.
// Everything outside is injected, as in lib/link.ts.

import type { Reply } from './link.ts';
import { backoffMs } from './shape.ts';
import { type HelloBody, MOD_VERSION } from './wire.ts';

export type T3Env = {
  T3CODE_THREAD_ID?: string;
  TMUX_PANE?: string;
  CLAUDECODE?: string;
  CLAUDE_PID?: string;
};

// The T3 thread this Claude reports to, '' for none. T3 sets T3CODE_THREAD_ID
// on each Claude it starts, and every process under that Claude inherits it.
// A tmux pane keeps today's hello. CLAUDECODE and CLAUDE_PID are what a Claude
// sets for the commands it runs, not in its own environment (measured
// 2026-12-21 under stream-json), so a Claude started from a T3 thread's shell
// carries them and never claims the thread.
export function t3ThreadOf(env: T3Env): string {
  if (env.TMUX_PANE || env.CLAUDECODE || env.CLAUDE_PID) return '';
  return env.T3CODE_THREAD_ID ?? '';
}

export type T3HelloFields = {
  sid: string;
  cwd: string;
  transcript: string;
  model: string;
  version: string;
  instance: string;
  t3Thread: string;
};

// The tmux-only fields are empty (contracts/lobby-api.md).
export function t3HelloBody(f: T3HelloFields): HelloBody {
  return {
    sid: f.sid, pane: '', tmux: '', session: '', cwd: f.cwd, transcript: f.transcript, model: f.model,
    version: f.version, mod: MOD_VERSION, instance: f.instance, ops: [], dropped: 0, t3Thread: f.t3Thread,
  };
}

export type T3HelloDeps = {
  post: (path: string, body: unknown) => Promise<Reply>;
  now: () => number;
  after: (ms: number, fn: () => void) => void;
  random: () => number;
  // Whether the server on the port is the real one (lib/listener.ts), asked
  // before every post; false waits and asks again.
  trusted?: () => Promise<boolean>;
};

export class T3Hello {
  #deps: T3HelloDeps;
  // Every (sid, transcript) reported since the module loaded, sent or still
  // retrying.
  #reported = new Set<string>();

  constructor(deps: T3HelloDeps) {
    this.#deps = deps;
  }

  has(sid: string, transcript: string): boolean {
    return this.#reported.has(`${sid}\n${transcript}`);
  }

  // Posts the hello once for its (sid, transcript). Retries on a network
  // failure, an untrusted listener or a 5xx; any other answer ends it. A 400
  // is a session-events from before T3 hellos, which refuses an empty pane.
  report(body: HelloBody): void {
    const key = `${body.sid}\n${body.transcript ?? ''}`;
    if (this.#reported.has(key)) return;
    this.#reported.add(key);
    void this.#attempt(body, 0);
  }

  async #attempt(body: HelloBody, fails: number): Promise<void> {
    let status = 0;
    try {
      if (!this.#deps.trusted || (await this.#deps.trusted())) {
        status = (await this.#deps.post('/mod/v1/hello', body)).status;
      }
    } catch {
      status = 0;
    }
    if (status !== 0 && status < 500) return;
    try {
      this.#deps.after(backoffMs(fails, this.#deps.random), () => { void this.#attempt(body, fails + 1); });
    } catch {
      // No timers any more: the module was unloaded.
    }
  }
}
