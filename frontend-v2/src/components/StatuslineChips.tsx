import { For, Match, Show, Switch, createMemo, onCleanup, type Component } from "solid-js";
import { statusRows } from "../logic/statusline.logic";

/**
 * The statusLine rows of a Claude session, under the Composer
 * (specs/004-text-view-footer, CONTEXT.md "Statusline chips"): each `|` part a
 * soft chip in its own colour, a row with no `|` one muted monospace line. On a
 * desktop a row wraps so every chip shows; on a phone it stays on one line, and
 * only a row wider than the screen fades at the right edge (app.css
 * `.tl-chips`, `data-overflow`).
 *
 * Nothing at all is rendered when there is nothing to show, so a session that
 * draws no statusLine keeps the Composer's old height.
 */
/** Marks a row `data-overflow` while its content is wider than the row, so
 *  the fade (chips.one-line-phone) draws only on a row that is cut. */
function watchOverflow(row: HTMLElement): void {
  if (typeof ResizeObserver === "undefined") return;
  const check = (): void => {
    row.toggleAttribute("data-overflow", row.scrollWidth > row.clientWidth);
  };
  const ro = new ResizeObserver(check);
  ro.observe(row);
  const mo = new MutationObserver(check);
  mo.observe(row, { childList: true, subtree: true, characterData: true });
  onCleanup(() => {
    ro.disconnect();
    mo.disconnect();
  });
}

export const StatuslineChips: Component<{ rows: readonly string[] }> = (props) => {
  const rows = createMemo(() => statusRows(props.rows));
  return (
    <Show when={rows().length > 0}>
      <div class="tl-chips">
        <For each={rows()}>
          {(row) => (
            <div class="tl-chips-row" ref={watchOverflow}>
              <Switch>
                <Match when={row.kind === "plain" ? row : null}>
                  {(plain) => <span class="tl-chips-plain">{plain().text}</span>}
                </Match>
                <Match when={row.kind === "chips" ? row : null}>
                  {(line) => (
                    <For each={line().chips}>
                      {(chip) => (
                        <span class="tl-chip">
                          <For each={chip}>
                            {(run) => (
                              <span
                                class="tl-chip-run"
                                data-colour={run.colour ? "" : undefined}
                                style={
                                  run.colour
                                    ? { "--c-dark": run.colour.dark, "--c-light": run.colour.light }
                                    : undefined
                                }
                              >
                                {run.text}
                              </span>
                            )}
                          </For>
                        </span>
                      )}
                    </For>
                  )}
                </Match>
              </Switch>
            </div>
          )}
        </For>
      </div>
    </Show>
  );
};
