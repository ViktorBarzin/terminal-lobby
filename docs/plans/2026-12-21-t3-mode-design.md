---
status: draft
plan: true
---

# T3 mode: T3 in the lobby pane, the lobby list on the left

The lobby keeps its session list and shows unmodified T3 in the session pane. Every T3 release reaches the lobby with no lobby work.

<p class="swatches"><span style="--c:#a5d8ff">users</span> <span style="--c:#b2f2bb">the lobby</span> <span style="--c:#ffd8a8">T3, unchanged</span> <span style="--c:#d3f9d8">our adapters</span></p>

<details><summary>Summary</summary>
T3 runs Claude for each user. The lobby lists T3 threads and frames T3 for the selected one. Adapters change two headers, fix sign-in in the frame and open T3's guest page. Viktor moves first, Emo one week later.
</details>

## The whole system

The lobby owns the list. T3 owns the conversation. Adapters sit between them.

```excalidraw
[
  {"type": "rectangle", "id": "user", "x": 0, "y": 150, "width": 180, "height": 80, "backgroundColor": "#a5d8ff", "label": {"text": "Emo or Viktor", "fontSize": 18}},
  {"type": "rectangle", "id": "guest", "x": 0, "y": 400, "width": 180, "height": 80, "backgroundColor": "#a5d8ff", "label": {"text": "Guest", "fontSize": 18}},
  {"type": "rectangle", "id": "lobbyz", "x": 260, "y": 0, "width": 330, "height": 330, "strokeStyle": "dashed", "strokeColor": "#868e96", "strokeWidth": 1, "backgroundColor": "transparent"},
  {"type": "text", "x": 274, "y": 10, "text": "Terminal Lobby page", "fontSize": 20, "strokeColor": "#495057"},
  {"type": "rectangle", "id": "list", "x": 290, "y": 60, "width": 270, "height": 70, "backgroundColor": "#b2f2bb", "label": {"text": "Left list + T3 list record", "fontSize": 16}},
  {"type": "rectangle", "id": "pane", "x": 290, "y": 200, "width": 270, "height": 90, "backgroundColor": "#b2f2bb", "label": {"text": "T3 mode: frame of\n/<env>/<thread>", "fontSize": 16}},
  {"type": "rectangle", "id": "edge", "x": 670, "y": 160, "width": 240, "height": 110, "backgroundColor": "#d3f9d8", "label": {"text": "Ingress + t3-dispatch\nheaders, sign-in in frame", "fontSize": 16}},
  {"type": "rectangle", "id": "groute", "x": 670, "y": 400, "width": 240, "height": 80, "backgroundColor": "#d3f9d8", "label": {"text": "Guest route\n/guest, /api/guest", "fontSize": 16}},
  {"type": "rectangle", "id": "t3", "x": 990, "y": 160, "width": 220, "height": 110, "backgroundColor": "#ffd8a8", "label": {"text": "User's own T3\nruns Claude", "fontSize": 18}},
  {"type": "rectangle", "id": "mod", "x": 990, "y": 20, "width": 220, "height": 80, "backgroundColor": "#d3f9d8", "label": {"text": "Claude mod:\nthread -> transcript", "fontSize": 16}},
  {"type": "arrow", "start": {"id": "user"}, "end": {"id": "list"}, "strokeColor": "#1971c2"},
  {"type": "arrow", "start": {"id": "list"}, "end": {"id": "pane"}, "strokeColor": "#495057", "label": {"text": "select", "fontSize": 14}},
  {"type": "arrow", "start": {"id": "pane"}, "end": {"id": "edge"}, "strokeColor": "#1971c2"},
  {"type": "arrow", "start": {"id": "edge"}, "end": {"id": "t3"}, "strokeColor": "#1971c2"},
  {"type": "arrow", "start": {"id": "guest"}, "end": {"id": "groute"}, "strokeColor": "#1971c2"},
  {"type": "arrow", "start": {"id": "groute"}, "end": {"id": "t3"}, "strokeColor": "#1971c2"},
  {"type": "arrow", "start": {"id": "list"}, "end": {"id": "t3"}, "strokeColor": "#495057", "label": {"text": "MCP: list, archive", "fontSize": 14}},
  {"type": "arrow", "start": {"id": "mod"}, "end": {"id": "list"}, "strokeColor": "#495057", "label": {"text": "links", "fontSize": 14}}
]
```

## When a thread leaves the list

A thread stays until a person closes it. T3 settling it changes nothing.

| Event | Lobby list |
|---|---|
| Launched from the lobby, or started by a person in T3 | joins |
| T3 settles it (idle 7 days, merge, Settle button) | stays |
| Closed in the lobby | T3 archives it, then it leaves |
| Archived in T3 | leaves |
| Started by an agent (helper, scheduled) | never joins |
| T3 restarts | stays, marked stale |

## Steps

Each step ends with a live check. Emo moves only after the restart check passes.

```excalidraw
[
  {"type": "rectangle", "id": "s1", "x": 0, "y": 0, "width": 180, "height": 90, "backgroundColor": "#d3f9d8", "label": {"text": "1. Headers,\nsign-in fixes", "fontSize": 16}},
  {"type": "rectangle", "id": "s2", "x": 210, "y": 0, "width": 180, "height": 90, "backgroundColor": "#b2f2bb", "label": {"text": "2. T3 mode\nin the pane", "fontSize": 16}},
  {"type": "rectangle", "id": "s3", "x": 420, "y": 0, "width": 180, "height": 90, "backgroundColor": "#b2f2bb", "label": {"text": "3. List record", "fontSize": 16}},
  {"type": "rectangle", "id": "s4", "x": 630, "y": 0, "width": 180, "height": 90, "backgroundColor": "#b2f2bb", "label": {"text": "4. Share links", "fontSize": 16}},
  {"type": "rectangle", "id": "s5", "x": 840, "y": 0, "width": 180, "height": 90, "backgroundColor": "#d3f9d8", "label": {"text": "5. Guest route", "fontSize": 16}},
  {"type": "rectangle", "id": "s6", "x": 1050, "y": 0, "width": 180, "height": 90, "backgroundColor": "#a5d8ff", "label": {"text": "6. Viktor 1 week,\nthen Emo", "fontSize": 16}},
  {"type": "arrow", "start": {"id": "s1"}, "end": {"id": "s2"}, "strokeColor": "#495057"},
  {"type": "arrow", "start": {"id": "s2"}, "end": {"id": "s3"}, "strokeColor": "#495057"},
  {"type": "arrow", "start": {"id": "s3"}, "end": {"id": "s4"}, "strokeColor": "#495057"},
  {"type": "arrow", "start": {"id": "s4"}, "end": {"id": "s5"}, "strokeColor": "#495057"},
  {"type": "arrow", "start": {"id": "s5"}, "end": {"id": "s6"}, "strokeColor": "#495057"}
]
```

| Limit | Why |
|---|---|
| Lobby keys do not work while the T3 frame has focus | Key forwarding needs a T3 patch |
| No lobby notifications for T3 threads | Out of scope |
| A guest message waits for the owner's answer | T3's guest share works that way |
| T3 threads have no Terminal view | T3 runs Claude without a terminal |

Spec: `specs/002-t3-mode/spec.md`. Research and the challenger findings: `specs/002-t3-mode/research.md`.
