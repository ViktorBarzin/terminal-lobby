import { afterEach, describe, expect, it, vi } from "vitest";
import { launchApp } from "../src/lib/t3-open";

const APP = "t3code://threads/env/mcp:1";

describe("launchApp", () => {
  afterEach(() => {
    document.body.innerHTML = "";
    vi.useRealTimers();
  });

  it("mode.open-elsewhere: on a desktop the app link goes through a hidden frame, not the lobby page", () => {
    // Navigating the lobby page itself to t3code:// counts as leaving it in
    // desktop Chrome and drops the lobby's live connections.
    vi.useFakeTimers();
    const assign = vi.fn();
    launchApp(APP, { coarsePointer: false, assign });
    expect(assign).not.toHaveBeenCalled();
    const frame = document.querySelector<HTMLIFrameElement>("iframe[data-t3-app-launch]");
    expect(frame?.getAttribute("src")).toBe(APP);
    expect(frame?.style.display).toBe("none");
    vi.advanceTimersByTime(5_000);
    expect(document.querySelector("iframe[data-t3-app-launch]")).toBeNull();
  });

  it("mode.open-elsewhere: on a phone the page itself opens the app link", () => {
    // iOS Safari opens apps only from a top-level navigation.
    const assign = vi.fn();
    launchApp(APP, { coarsePointer: true, assign });
    expect(assign).toHaveBeenCalledWith(APP);
    expect(document.querySelector("iframe[data-t3-app-launch]")).toBeNull();
  });
});
