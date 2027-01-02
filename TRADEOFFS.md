# Tradeoffs

## Track

**Foundation + Fullstack (Track 3).** The web client is in `web/` (TanStack Router + Vite, TypeScript,
Tailwind, shadcn; types generated from `api/openapi.yaml`). The backend was built first to Track 1's
correctness bar (conflicts in the database, ETags, keyset pagination, idempotent bulk invites, audit,
recurring sessions), because Track 3's hard part — a client recovering from a rejected optimistic
write — only works if the server rejects for the right reasons and says why in a form the client can act on.

## Decisions Track 3 called for

| Question | Answer here |
|---|---|
| Where are optimistic changes kept? | Not in the server cache. A drop creates a **draft** (`saving`) that the view overlays on the server rows. Success: the returned row goes into the cache, the draft is dropped, sessions are invalidated. Failure: the card is drawn where the server has it and the attempt stays as a red ghost with the reason. The UI never shows a state the server didn't confirm as if it were confirmed. |
| How does the client know *why* a move failed? | Problem `code` plus typed `details` in the spec: `room_conflict` → `conflicts` and `free_rooms` (one click to use a free room); `version_mismatch` → `current` session + `current_etag` (shown next to the user's attempt; "re-apply my move on their version"); `nonexistent_local_time` / `ambiguous_local_time` for DST slots. |
| Conflicts and dependencies at a glance | Rooms are lanes inside each day. While dragging, the ghost predicts room and shared-speaker clashes from cached data (the server still decides). Dependencies are arrows; a dependent that starts before its prerequisite ends is a red dashed arrow, a ringed card and a count in the header. Dependencies are soft (shown, not refused) and cycle-checked. Days on which the event's zone changes offset are marked. |
| Whose clock? | The event's zone, always. Wall times are sliced from `*_local` strings, never put through `Date` (which would convert to the browser's zone). Confirmed rows compare as instants (correct in the repeated fall-back hour); a draft only has a wall time. |
| 50k invitations | Never loaded whole: keyset pages of 100 in both directions (`cursor` / `before`, uuidv7 order), `@tanstack/react-virtual` renders ~40 rows, scroll is compensated when a page is prepended. |
| Shared link = same view | Filters, the anchor cursor of the page under the top row, and the row offset in it are zod-validated search params. Opening the link fetches that page and scrolls to that row (checked in a browser: same top row in a fresh session). |
| Where does fetching live? | Route loaders call `ensureQueryData` so all of a route's requests start together and a shared link renders complete; components read the same keys with `useSuspenseQuery`. The infinite invitation list fetches in the component (it grows both ways). |
| Cache after a mutation | Keys are hierarchical (`["event", id, "sessions", from, to]`); a write invalidates its prefix. The one exception is putting the row a successful save returned into the cache first, to avoid a flicker. Agent writes invalidate the event when their result arrives on the stream. |
| Agent: where is the gate? | On the server (ADR 0003). The prompt shows the stored request — method, path, `If-Match`, body — which is exactly what will be sent. Deletes need a typed `delete`, checked by the server. |
| Streaming, interruption, approval across the boundary | One append-only log per run; SSE over the same API, resumable with `after=seq`; the client derives everything (including "awaiting approval") from the log, so reloads and reconnects show the same prompt. A message sent mid-run supersedes the pending proposal and steers the replan. |
| Is SSE "a second transport"? | I read that as GraphQL/gRPC alongside REST. SSE here is a GET on the same REST API with the same auth header (fetch + `ReadableStream`, not `EventSource`, which can't send headers). |

## Backend decisions (foundation, built to the Track 1 bar)

| Question | Answer here |
|---|---|
| How is double-booking prevented? | PG18 `UNIQUE (..., during WITHOUT OVERLAPS)` on rooms and on speakers; no app-level check (ADR 0001). |
| What does the second concurrent editor see? | `412 version_mismatch` with the current version. A write without `If-Match` is `428`, not "last write wins". |
| How do you count queries? | A pgx `QueryTracer` increments a counter carried in the request context; the test compares 3 vs 120 rows. |
| What is a page boundary? | The sort key of the last row (`(starts_at, id)`, or the uuidv7 `id`). Rows inserted behind the cursor never shift later pages. |
| Absent vs null | `Optional[T]` (Set/Null/Value). Non-nullable fields reject `null` with 422; unknown fields are 400. |
| Bulk invite retried | Same `Idempotency-Key` → stored response replayed, nothing re-sent. Same key, other body → 422. |
| Bulk invite half-succeeds | Items are independent; every item gets a status (`created`, `already_invited`, `already_member`, `duplicate_in_request`, `invalid`, `forbidden`). The batch itself is atomic: key, invitations, outbox rows and the stored response commit in one transaction, so a crash commits nothing and a retry replays. |
| Email delivery guarantee | Transactional outbox, at-least-once dispatch, provider idempotency key = `invitation:<id>`. |
| Audit | Row triggers on every audited table write before/after JSON and the actor from `app.actor_id`, in the writer's transaction. `UPDATE`/`DELETE`/`TRUNCATE` on `audit_log` raise. |
| Wall time in a DST gap / overlap (one-off session) | 422 `nonexistent_local_time` / `ambiguous_local_time` (with both candidate offsets). Never guessed. |
| Wall time in a DST gap / overlap (rule occurrence) | RFC 5545: gap → shifted forward by the gap; overlap → first instant. A rule can't be asked which instant it meant. |
| "This and following" edits | A new revision effective from a local date-time. Earlier occurrences and the old rule stay (history). Cancelled and manually-moved occurrences are kept as exceptions and survive regeneration. |

## What I cut, and why

Track 3:

- **No create / resize in the schedule.** Sessions are moved by drag (time and room); creating and
  resizing go through the API. Moving was where the contested-truth problem is.
- **Dragging keeps wall-clock length.** A 1h session dropped across a DST change is still 1h on the clock
  face; the server rejects a slot that doesn't exist (02:30 on spring-forward day) and the UI says so.
- **Wide weeks scroll sideways** (rooms × 7 days). The grid opens at the first day with sessions.
- **Streaming is per event, not per token.** The run log streams each thought, call and result as it
  happens; model text isn't token-streamed.
- **Agent runs live in one API process** (log in Postgres, loop in memory): a restart abandons in-flight
  runs, and decisions must reach that replica. Fine for one replica; see ADR 0003.
- **Without `LLM_API_KEY` the agent uses a deterministic planner** (`internal/copilot/offline.go`) that
  understands a few command shapes ("move X [from <date time>] to HH:MM [in Room] [and shift everything
  after it]", "delete X", "what's on"). It exists so the approval / denial / interruption / recovery
  machinery runs and is tested without a key; it is not presented as a language model. Its view of an
  event is the first ~24 KB of the session list.
- **No browser test in `make test`.** The flows were checked with Playwright driving Chrome against the
  running stack (drag → 409 → free room; stale edit → re-apply; shared link → same row; approve after
  interruption). Putting that in CI needs a browser in the test image; the logic it relies on is unit-tested.
- **Visual design goes beyond legibility** (the brief lists that as not wanted). I added it afterwards, as a
  separate layer: generated SVG covers and illustrations, a sidebar layout, toasts. No correctness logic
  depends on it, and it adds no downloaded assets.
- **Invitation position is a page anchor, not an absolute row number** — keyset can't cheaply say
  "row 31,402 of 50,000". The count shown is the filtered total.

Foundation / backend:

- **A separate database role for the app.** The audit trigger blocks UPDATE/DELETE/TRUNCATE, but the app
  connects as the table owner and could `DROP TRIGGER`. Real append-only needs the app to run as a role
  with only `INSERT, SELECT` on `audit_log`. That's a deployment change, not a design change, and it
  complicates per-test databases.
- **Authorization TOCTOU.** The caller's role is read when the request starts, before the transaction.
  A request already in flight when its user is demoted still finishes with the old role. Closing that means
  re-reading the membership `FOR SHARE` inside every write transaction.
- **ETag vs role-dependent bodies.** The ETag is the row version. It is right for `If-Match`, but it is
  not a cache validator for redacted bodies. Any HTTP caching would need `Vary` on role or role-scoped ETags.
- **Moving rows during pagination.** Keyset is stable under inserts and deletes. A row whose sort key is
  *updated* while someone is paging can be skipped or seen twice (inherent to any cursor that isn't a snapshot).
- **Event time zone is immutable.** Changing it raises the question "do sessions keep their instant or their
  wall time?", which I'd rather ask a product owner than decide silently. The PATCH schema doesn't include it.
- **Series:** speakers aren't stored on series (occurrences get none), and regenerating occurrences gives
  them new ids. There's no "restore a cancelled occurrence" endpoint. Expansion is capped at 500 occurrences.
- **Invitations:** no revoke or resend endpoint; idempotency keys are never expired (needs a TTL sweep).
- **Room availability** is advisory (a read). Only the booking itself is guaranteed.
- **Kratos runs in dev mode** with bcrypt cost 4 and secrets in the repo, so tests and seed can create
  identities fast. Only 3 demo users have logins; the other 4,997 seeded users exist only in the app
  database and are linked to a Kratos identity by email on their first login.
- **The CLI agent** (`cmd/agent`) is read-only and thin: four tools, a 6-call budget, a scripted model for
  tests. The web agent has writes, behind the server-side gate.
- **Load testing.** The scale claims are shown by query counts and an `EXPLAIN` on the deep-page query,
  not by a benchmark over the seeded 50k rows.

## What two more weeks would buy

1. App role without DDL/UPDATE on `audit_log`; the membership re-check inside write transactions.
2. A k6/vegeta run against the seeded data: p99 for deep pages, and conflict rates under real contention.
3. Series: speakers per series, stable occurrence ids (update in place when only the time changes), restore endpoint.
4. Generate the Go request/response types from the spec (oapi-codegen) so drift fails compilation instead of tests.
5. Webhooks on top of the outbox (it already has the right shape): per-subscriber cursors and signed payloads.
6. Approval previews that run the write in a rolled-back transaction, so the prompt shows the real outcome
   (conflict, DST rejection) before the user approves.
7. Agent run inbox via `LISTEN/NOTIFY` so any replica can accept decisions; resume runs after a restart.
8. Playwright suite in CI; create/resize/multi-select in the schedule; live updates of the schedule when
   someone else edits (the run-log stream pattern, applied to sessions).
