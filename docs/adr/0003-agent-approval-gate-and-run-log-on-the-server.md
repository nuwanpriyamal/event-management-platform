# ADR 0003: The agent's approval gate and its state live on the server, in an append-only log

## Decision

The agent loop runs in the API process (`internal/copilot`), not in the browser.

- A write the model proposes is turned into the exact HTTP request(s) it would send (method, path,
  `If-Match` read at proposal time, JSON body) and stored in `agent_events` as `approval_required`.
  The loop then blocks on a channel that only `POST /agent/runs/{id}/decisions` can feed.
- On approval the loop sends **the stored requests**, not a fresh model output. What the user approved
  is byte-for-byte what is sent. Because `If-Match` was pinned when the prompt was built, an approval
  cannot land on a version of the session the user did not see (it gets 412 and is reported not applied).
- Destructive proposals need `confirm: "delete"` in the decision; the server checks it.
- A message posted while a proposal is pending supersedes it (logged as `superseded`); the model gets
  "not applied, superseded" plus the new instruction and replans from where it is.
- A denied proposal's fingerprint is remembered; the same change proposed again is refused without
  asking the user twice.
- The agent calls the public API with the user's own session token. No elevated key exists.
- Everything (messages, tool calls and results, proposals, decisions, outcomes) is appended to
  `agent_events (run_id, seq)`. The browser streams it as server-sent events over the same HTTP API and
  resumes with `?after=<seq>`. The client derives "awaiting approval" from the log; it keeps no flag of
  its own.

## Rejected alternatives

- **Loop in the browser, gate in the UI.** The approval would be a button in code the model's output
  flows through; nothing on the server would stop a write that skipped it. It also dies with the tab.
- **Gate as a system-prompt instruction** ("ask before writing"). The brief rules this out, and it is
  exactly what injected text in event data is written to defeat.
- **WebSocket with server-held session state.** Needs reconnection and replay logic of its own, and is
  a second transport. An append-only log plus `after=seq` gives replay for free and survives reloads,
  second tabs and network drops with the same code path.

## Consequences

- Tests assert the call log, not only final state: no `PATCH` before the decision, none after a denial
  (`internal/app/copilot_test.go`; they fail if the executor runs before the prompt).
- A run lives in one API process. The log is in Postgres, so any replica can serve the stream, but
  decisions must reach the replica running the loop; a restart abandons in-flight runs (status stays
  `running`). Moving the inbox to `LISTEN/NOTIFY` or a queue would remove that limit.
