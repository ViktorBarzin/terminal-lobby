// Idle compaction (specs/003-idle-compaction): a large Claude session that
// goes quiet is compacted 5 minutes before its prompt cache expires, so the
// person who comes back after the expiry sends a summary rather than the whole
// conversation again. Claude Code's own idle compaction does not fire through
// the Agent Pool (research R1), so the mod does it. The engine is injected,
// so the logic runs the same under `node --test` and inside Claude Code.

import type { IdleCompactEvent } from './wire.ts';

// How long before the reported cache expiry the compaction runs.
export const IDLE_COMPACT_MARGIN_MS = 300_000;

export type IdleCompactConfig = { enabled: boolean; minTokens: number };

const OFF: IdleCompactConfig = { enabled: false, minTokens: 0 };

// The hello reply's `idleCompact`. A reply without it, or with fields of the
// wrong kind, is off: an older session-events never turns the feature on.
export function parseIdleCompact(body: unknown): IdleCompactConfig {
  if (typeof body !== 'object' || body === null || !('idleCompact' in body)) return OFF;
  const ic = body.idleCompact;
  if (typeof ic !== 'object' || ic === null || !('enabled' in ic) || !('minTokens' in ic)) return OFF;
  const { enabled, minTokens } = ic;
  if (enabled !== true || typeof minTokens !== 'number' || !Number.isFinite(minTokens) || minTokens <= 0) return OFF;
  return { enabled: true, minTokens };
}

export type SessionStatus = 'busy' | 'waiting' | 'idle';

// What `$.session.usage()` says, cut to what the decision reads.
export type IdleCompactUsage = {
  tokens?: number;
  promptCache?: { isWarm: boolean; expiresAt?: number; ttl: '5m' | '1h' };
};

export type IdleCompactDeps = {
  usage: () => Promise<IdleCompactUsage>;
  // What the session is doing now; undefined when the engine does not say.
  state: () => Promise<SessionStatus | undefined>;
  after: (ms: number, fn: () => void) => { cancel: () => void };
  // `$.session.compact()`: `{ skip }` when a hook vetoed it; rejects mid-turn.
  compact: () => Promise<{ skip?: string; tokensBefore?: number }>;
  send: (ev: IdleCompactEvent) => void;
  now: () => number;
};

type Outcome = IdleCompactEvent['outcome'];

// One per module load. A quiet spell runs from one turn's start to the next;
// in it the session is compacted at most once and a skip is logged at most
// once. A timer a new turn clears logs nothing.
export class IdleCompact {
  #deps: IdleCompactDeps;
  #config: IdleCompactConfig = OFF;
  #timer: { cancel: () => void } | null = null;
  // The expiry the armed timer was set for.
  #armedFor = 0;
  // Bumped by every cancel, so an arm or a fire that was reading the engine
  // when the session moved on drops what it read.
  #gen = 0;
  #compactedSinceTurn = false;
  // Claude Code's session.state stays idle while a background shell or a
  // Monitor runs, so a classic Stop's list of in-flight work is the only word
  // on those. An interrupted or failed turn ends with no list and leaves the
  // last Stop's word standing; work launched in that turn goes unheard.
  #turnEndListedBackgroundWork = false;
  // Whether the last main turn has ended. A module that heard no turn end
  // since the last turn start arms nothing. A compaction inside a turn,
  // Claude's auto-compaction at its own limit, says nothing about the quiet
  // spell after it: the turn can grow past the threshold again.
  #turnEnded = false;
  #spellLogged = false;
  #shortTtlLogged = false;

  constructor(deps: IdleCompactDeps) {
    this.#deps = deps;
  }

  // From each hello reply. Turning on while the session sits idle after a
  // turn end this instance heard arms at once, for a re-hello that follows a
  // session-events restart. A module that loads into an idle session heard
  // no turn end, cannot tell what runs in the background, and arms nothing
  // until the next turn ends.
  setConfig(config: IdleCompactConfig): void {
    this.#config = config;
    if (!config.enabled) {
      this.#cancel();
      return;
    }
    if (this.#timer === null) void this.#armIfIdle();
  }

  // `session.state`: idle with nothing waiting on the person, after a turn
  // end, arms the timer; anything but idle clears it.
  onState(status: SessionStatus, waitingFor?: string): void {
    if (status !== 'idle' || waitingFor !== undefined) this.#cancel();
    else if (this.#turnEnded) void this.#arm();
  }

  // `turn.start`: a new quiet spell begins when the main loop's turn ends. A
  // subagent's or a fork's turn, our own compaction's summarizer among them,
  // runs in a loop of its own and leaves the main turn's state be.
  onTurnStart(loop: { agentId?: string }): void {
    if (loop.agentId !== undefined) return;
    this.#cancel();
    this.#compactedSinceTurn = false;
    this.#turnEnded = false;
    this.#spellLogged = false;
  }

  // The main turn's end. A classic Stop gives how many background tasks,
  // shells, monitors, agents and workflows, it left running; work still
  // running keeps the session busy until the turn its result starts
  // (compact.idle-means-quiet). An Interrupt or a StopFailure is `unlisted`
  // and keeps what the last Stop listed.
  onTurnEnd(backgroundTasks: number | 'unlisted'): void {
    if (backgroundTasks !== 'unlisted') this.#turnEndListedBackgroundWork = backgroundTasks > 0;
    this.#turnEnded = true;
    if (this.#timer === null) void this.#armIfIdle();
  }

  // Any main-thread compaction that installed a summary, ours or Claude's
  // own, after the turn ended: the session needs no other until its next
  // turn (compact.built-in-first). One inside a turn does not count.
  onCompacted(): void {
    if (this.#turnEnded) this.#compactedSinceTurn = true;
  }

  // True while this instance's own $.session.compact() runs, so the level can
  // mark the compaction as the idle one (compact.silent).
  #compacting = false;
  get compacting(): boolean {
    return this.#compacting;
  }

  async fire(): Promise<void> {
    const gen = this.#gen;
    try {
      if (!this.#config.enabled) return;
      const usage = await this.#deps.usage();
      if (gen !== this.#gen) return;
      const cache = usage.promptCache;
      // A request since the timer was set (a background agent's) moved the
      // expiry on; the compaction follows it.
      if (cache?.expiresAt !== undefined && cache.expiresAt > this.#armedFor) {
        await this.#arm();
        return;
      }
      const tokens = usage.tokens ?? 0;
      const status = await this.#deps.state();
      if (gen !== this.#gen) return;
      const idleWithNoBackgroundAgent = status === 'idle';
      if (!idleWithNoBackgroundAgent || !this.#turnEnded || this.#turnEndListedBackgroundWork) return this.#skip(tokens, 'busy');
      if (this.#compactedSinceTurn) return this.#skip(tokens, 'already-compacted');
      if (!cache?.isWarm) return this.#skip(tokens, 'cache-cold');
      if (tokens < this.#config.minTokens) return this.#skip(tokens, 'below-threshold');
      // One attempt per quiet spell, whatever comes of it: nothing retries.
      this.#compactedSinceTurn = true;
      this.#spellLogged = true;
      let r: { skip?: string; tokensBefore?: number };
      this.#compacting = true;
      try {
        r = await this.#deps.compact();
      } catch (err) {
        this.#send('failed', tokens, err instanceof Error ? err.message : String(err));
        return;
      } finally {
        this.#compacting = false;
      }
      if (r.skip !== undefined) this.#send('skipped', tokens, 'vetoed');
      else this.#send('compacted', r.tokensBefore ?? tokens);
    } catch {
      // The engine went away under the fire; Claude runs on.
    }
  }

  #cancel(): void {
    this.#gen++;
    const t = this.#timer;
    this.#timer = null;
    try {
      t?.cancel();
    } catch {
      // A timer from an unloaded module is gone already.
    }
  }

  async #armIfIdle(): Promise<void> {
    const gen = this.#gen;
    try {
      const status = await this.#deps.state();
      if (gen === this.#gen && this.#timer === null && this.#turnEnded && status === 'idle') await this.#arm();
    } catch {
      // The next idle state arms it.
    }
  }

  async #arm(): Promise<void> {
    this.#cancel();
    const gen = this.#gen;
    if (!this.#config.enabled) return;
    try {
      const usage = await this.#deps.usage();
      if (gen !== this.#gen || !this.#config.enabled) return;
      const cache = usage.promptCache;
      if (cache?.expiresAt === undefined) return;
      // With a 5-minute cache "5 minutes before expiry" is the turn's own end:
      // compacting then would compact after every pause.
      if (cache.ttl !== '1h') {
        if (!this.#shortTtlLogged) {
          this.#shortTtlLogged = true;
          this.#send('skipped', usage.tokens ?? 0, 'short-ttl');
        }
        return;
      }
      this.#armedFor = cache.expiresAt;
      const ms = Math.max(0, cache.expiresAt - IDLE_COMPACT_MARGIN_MS - this.#deps.now());
      this.#timer = this.#deps.after(ms, () => {
        if (gen !== this.#gen) return;
        this.#timer = null;
        void this.fire();
      });
    } catch {
      // No usage or no timers (the module unloaded): nothing is armed.
    }
  }

  #skip(tokens: number, reason: string): void {
    if (this.#spellLogged) return;
    this.#spellLogged = true;
    this.#send('skipped', tokens, reason);
  }

  #send(outcome: Outcome, tokens: number, reason?: string): void {
    try {
      this.#deps.send({ type: 'idle_compact', t: this.#deps.now(), outcome, tokens, ...(reason === undefined ? {} : { reason }) });
    } catch {
      // Reporting never gets in Claude's way.
    }
  }
}
