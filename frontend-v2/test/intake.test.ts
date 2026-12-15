import { afterEach, describe, expect, it, vi } from "vitest";
import { holdIntake, intakeBusy, whenIntakeIdle } from "../src/deploy/intake";

afterEach(() => vi.useRealTimers());

describe("intake holds", () => {
  it("is busy while any hold is open, and calls the waiters when the last one closes", () => {
    const a = holdIntake();
    const b = holdIntake();
    const idle = vi.fn();
    whenIntakeIdle(idle);
    expect(intakeBusy()).toBe(true);
    a();
    a(); // a second release of the same hold counts once
    expect(idle).not.toHaveBeenCalled();
    b();
    expect(intakeBusy()).toBe(false);
    expect(idle).toHaveBeenCalledTimes(1);
  });

  it("lets go by itself after its limit, so a lost dragleave cannot hold updates forever", () => {
    vi.useFakeTimers();
    holdIntake(1_000);
    expect(intakeBusy()).toBe(true);
    vi.advanceTimersByTime(1_000);
    expect(intakeBusy()).toBe(false);
  });

  it("calls a waiter at once when nothing is held, and not after it is cancelled", () => {
    const now = vi.fn();
    whenIntakeIdle(now);
    expect(now).toHaveBeenCalledTimes(1);
    const release = holdIntake();
    const later = vi.fn();
    const cancel = whenIntakeIdle(later);
    cancel();
    release();
    expect(later).not.toHaveBeenCalled();
  });
});
