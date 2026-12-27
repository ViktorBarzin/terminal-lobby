import { For, createSignal, onCleanup, onMount, type Component, type JSX } from "solid-js";
import { Dynamic } from "solid-js/web";
import type { MachineBox } from "../diagnostics/status";
import { currentMachineBox, onMachineBox, startMachineFastPoll } from "../lib/lobby-api";

/**
 * The Machine card: the whole box at a glance, at the top of the Text view's
 * right margin (specs/004-text-view-footer User Story 2, CONTEXT.md "Machine
 * card"), modelled on T3 Code's machine card.
 *
 * It reads tmux-api's /machine every 5 s while it is mounted and the tab is
 * visible (startMachineFastPoll), so TextView mounts it only while the margin
 * is open and the view is on screen. A failed read keeps the last figures and
 * dims them; the card never says the box is down, for the reason fetchMachine
 * gives: a box that did not answer one read is not reporting, not down.
 */

/** The Disk I/O word for each stall tier, and whether it wears the warning tone. */
const IO_WORD: Record<MachineBox["ioTier"], { word: string; warn: boolean }> = {
  fine: { word: "Fine", warn: false },
  busy: { word: "Busy", warn: true },
  "very-busy": { word: "Very busy", warn: true },
  unknown: { word: "Not available", warn: false },
};

/** MB as GB with one decimal, the way Right now prints memory. */
const memGb = (mb: number): string => (mb / 1024).toFixed(1);

/** Bytes as whole GB (1024³), the way `df -h` prints a disk this size. */
const diskGb = (bytes: number): string => String(Math.round(bytes / 1024 ** 3));

interface Row {
  label: string;
  value: string;
  warn?: boolean;
}

function rowsOf(box: MachineBox | null): Row[] {
  const none = "…";
  if (!box) {
    return ["CPU", "Memory", "Disk", "Disk I/O"].map((label) => ({ label, value: none }));
  }
  const io = IO_WORD[box.ioTier];
  return [
    { label: "CPU", value: box.cpuPct === null ? none : `${Math.round(box.cpuPct)}%` },
    { label: "Memory", value: `${memGb(box.memUsedMb)} of ${memGb(box.memTotalMb)} GB` },
    { label: "Disk", value: `${diskGb(box.diskUsedBytes)} of ${diskGb(box.diskTotalBytes)} GB` },
    { label: "Disk I/O", value: io.word, warn: io.warn },
  ];
}

export const MachineCard: Component<{
  /** Open Right now in Settings. Absent, the card is not a button. */
  onOpen?: () => void;
}> = (props) => {
  const [box, setBox] = createSignal<MachineBox | null>(currentMachineBox());
  const [stale, setStale] = createSignal(false);
  onMount(() => {
    const stopBox = onMachineBox(setBox);
    const stopPoll = startMachineFastPoll({ onRead: (report) => setStale(report === null) });
    onCleanup(() => {
      stopBox();
      stopPoll();
    });
  });

  const body = (): JSX.Element => (
    <>
      <span class="tl-machine-title">Machine</span>
      <For each={rowsOf(box())}>
        {(row) => (
          <span class="tl-machine-row" data-tone={row.warn ? "warn" : undefined}>
            <span class="tl-machine-label">{row.label}</span>
            <span class="tl-machine-value">{row.value}</span>
          </span>
        )}
      </For>
    </>
  );

  return (
    <Dynamic
      component={props.onOpen ? "button" : "div"}
      class="tl-machine"
      data-stale={stale() ? "true" : undefined}
      {...(props.onOpen
        ? {
            type: "button",
            title: "Open Right now in Settings",
            onClick: () => props.onOpen?.(),
          }
        : {})}
    >
      {body()}
    </Dynamic>
  );
};
