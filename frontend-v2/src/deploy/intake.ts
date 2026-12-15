/**
 * What the page is taking in right now: a file being dragged over it, or an
 * upload and the typing of its path. The deploy healer reads it so an update
 * never reloads the page under one (healer.ts).
 *
 * Measured 2026-12-15 on emo's switch record: away to fetch a photo, he dragged
 * it back onto the page; coming back was an "open", so the waiting update
 * reloaded the page while the photo was still uploading, and its path never
 * reached the Terminal.
 */

/** How long one hold can last at most. A drag whose leave event the browser
 *  never sends must not keep every later update away. */
const INTAKE_MAX_MS = 60_000;

let open = 0;
const waiters = new Set<() => void>();

/** Hold the page while something comes in. Returns the release; calling it
 *  again is a no-op, and it lets go by itself after `maxMs`. */
export function holdIntake(maxMs: number = INTAKE_MAX_MS): () => void {
  open++;
  let done = false;
  const release = (): void => {
    if (done) return;
    done = true;
    clearTimeout(timer);
    open--;
    if (open > 0) return;
    const now = [...waiters];
    waiters.clear();
    for (const w of now) w();
  };
  const timer = setTimeout(release, maxMs);
  return release;
}

export function intakeBusy(): boolean {
  return open > 0;
}

/** Call `cb` once nothing is held: at once when nothing is. Returns a cancel. */
export function whenIntakeIdle(cb: () => void): () => void {
  if (open === 0) {
    cb();
    return () => {};
  }
  waiters.add(cb);
  return () => {
    waiters.delete(cb);
  };
}
