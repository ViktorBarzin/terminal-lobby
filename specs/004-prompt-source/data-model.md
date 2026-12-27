# Data model: Prompt source

## Prompt source (on a user event)

| Field | Values | Set when |
|---|---|---|
| `source` | `text-view` | the prompt record's origin is the lobby's mod (`kind` `plugin`, `name` `terminal-lobby`) |
| | `terminal` | the origin's `kind` is `human` or `composer` |
| | absent | anything else, or no origin |

Only a prompt's user event carries it. Subagent prompts, tool results, meta rows and queued prompts never do.

## Prompt source setting (roamed prefs)

| Path | Type | Default |
|---|---|---|
| `textView.showPromptSource` | boolean | `false` |

Any value other than `true` reads as `false`.
