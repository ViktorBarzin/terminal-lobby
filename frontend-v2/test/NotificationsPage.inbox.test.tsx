import { describe, it, expect, beforeEach, afterEach } from "vitest";
import { render, cleanup, fireEvent } from "@solidjs/testing-library";
import { createPrefsStore } from "../src/store/prefs";
import { NotificationsPage } from "../src/components/settings/pages/NotificationsPage";

/** lobby.push: the inbox push is on by default and has its own setting. */
beforeEach(() => localStorage.clear());
afterEach(cleanup);

describe("Settings > Notifications, the inbox push", () => {
  // lobby.push
  it("is a switch of its own, on by default, that turns the push off", () => {
    const prefs = createPrefsStore({ fetchImpl: async () => new Response("{}", { status: 200 }) });
    const { getByLabelText } = render(() => <NotificationsPage prefs={prefs} />);
    const sw = getByLabelText("When someone sends you a message") as HTMLInputElement;
    expect(sw.checked).toBe(true);
    fireEvent.change(sw, { target: { checked: false } });
    expect(prefs.prefs().notify.onInbox).toBe(false);
    // The other two are untouched.
    expect(prefs.prefs().notify.onDone).toBe(true);
    expect(prefs.prefs().notify.onAwaiting).toBe(true);
    prefs.dispose();
  });
});
