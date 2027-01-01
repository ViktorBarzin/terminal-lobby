import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { fetchWithDeadline } from "../src/lib/http";
import { RECHECK_MS, resetSignIn, signInLost } from "../src/lib/signin";
import { SseClient, type EventSourceLike } from "../src/sse/client";

/**
 * During an Authentik outage every request answers 401. An open tab polled
 * into that at 50-60 requests a minute and CrowdSec banned the client. These
 * pin the gate: one 401 parks the tab, parked loops send nothing, and the
 * minute check brings everything back without a reload.
 */
describe("sign-in lost gate", () => {
  let status = 401;
  const calls: string[] = [];

  beforeEach(() => {
    vi.useFakeTimers();
    resetSignIn();
    status = 401;
    calls.length = 0;
    vi.stubGlobal("fetch", async (u: string) => {
      calls.push(u);
      return new Response("{}", { status });
    });
  });
  afterEach(() => {
    resetSignIn();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("a 401 parks every request until the minute check answers OK", async () => {
    await fetchWithDeadline("/api/sessions");
    expect(signInLost()).toBe(true);

    // A poller's next turns: answered locally, nothing sent.
    for (let i = 0; i < 20; i++) expect((await fetchWithDeadline("/api/pane")).status).toBe(401);
    expect(calls).toEqual(["/api/sessions"]);

    // The minute check, still refused: stays parked, one request.
    await vi.advanceTimersByTimeAsync(RECHECK_MS);
    expect(calls.filter((u) => u.endsWith("/whoami"))).toHaveLength(1);
    expect(signInLost()).toBe(true);

    // Sign-in back: the next check clears the state and requests flow again.
    status = 200;
    await vi.advanceTimersByTimeAsync(RECHECK_MS);
    expect(signInLost()).toBe(false);
    expect((await fetchWithDeadline("/api/pane")).status).toBe(200);
  });

  it("the SSE client opens no stream while signed out, and reconnects after", async () => {
    const opened: string[] = [];
    const client = new SseClient({
      session: "s",
      url: (s) => `/events/${s}`,
      onEvent: () => {},
      createSource: (url) => {
        opened.push(url);
        return {
          onopen: null,
          onerror: null,
          onmessage: null,
          close: () => {},
        } as EventSourceLike;
      },
    });
    await fetchWithDeadline("/api/sessions");
    client.connect();
    await vi.advanceTimersByTimeAsync(RECHECK_MS / 2);
    expect(opened).toHaveLength(0);

    status = 200;
    await vi.advanceTimersByTimeAsync(RECHECK_MS);
    expect(opened).toHaveLength(1);
    client.close();
  });
});
