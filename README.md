# Event Management Platform

Go · REST/JSON · OpenAPI 3 · goqu · sqlx + pgx · **PostgreSQL 18** · SQL migrations · Ory Kratos
Web: TanStack Router + Vite · TypeScript · Tailwind · shadcn · types generated from the OpenAPI spec

Track: **Foundation + Fullstack (Track 3)**. The backend is built to the Track 1 correctness bar
(it is what lets the client recover from rejected optimistic writes).
See [TRADEOFFS.md](TRADEOFFS.md), [AI-WORKFLOW.md](AI-WORKFLOW.md), [docs/design.md](docs/design.md) and [docs/adr](docs/adr).

## Run it

```sh
make up && make seed && make test
```

Needs only Docker. `make up` starts Postgres 18, Kratos, the API (port 8080) and the web client
(**http://localhost:3000**) and waits until healthy. `make seed` loads 50 events, 5,000 users and 50,000
invitations. `make test` runs the Go suite (unit, integration, contract, agent) against the running stack,
then the web checks (generated types match the spec, typecheck, unit tests). `make down` removes
everything, including volumes. `make web-dev` runs the client with hot reload on :5173 (Node 22).

## The web client

Sign-in with demo-account cards, an events overview with generated cover art, and per-event pages for
the schedule, invitations and the assistant. All artwork is drawn in code (SVG), so nothing is downloaded
and it works offline. Light and dark themes follow the system setting.

Open http://localhost:3000 and sign in as alice (prefilled).

- **New event** (button on the events page, or the sidebar): title, time zone, start and end, rooms. The
  form shows the zone's UTC offset and warns when the dates span a clock change. You become its admin.
  In the schedule, **Add session** creates sessions; a clash offers the free rooms. Double-click a
  session (or click it, then **Edit or delete**) to change its title, time, room or the sessions it
  comes after, or to delete it.
- **People**: the roster with role changes and removal (admins), and bulk invites with a result per email.
- **History**: the audit log, newest first, with what changed in each edit.
- **Settings**: edit the event, add and delete rooms, delete the event (type its name to confirm).
- Tabs and buttons appear according to `my_permissions`, which the API returns from the same
  `role_permissions` table it enforces: sign in as carol (attendee) and only Schedule and Assistant show.

Open **Spring Forward Summit (NYC)**:

- **Schedule** — a week in the event's zone, rooms as lanes, dependency arrows (one is violated on
  purpose: red dashed), "clocks change" on 8 March. Drag a card: the ghost predicts room/speaker clashes.
  Drop it on a taken slot → it snaps back, your attempt stays as a red ghost with the reason and the free
  rooms to use instead. Edit the same session from another tab (or `curl`) and then drag it → you see their
  version next to yours and can re-apply your move on top.
- **Invitations** — 1,000 for this event, 50k overall, rendered virtually. Filter, scroll far, copy the
  URL into another window: same filters, same top row.
- **Assistant** (the agent) — e.g. `move Room A: Keynote from 2026-03-07 14:30 to 16:00`. Reads stream in; the write
  waits in an approval card that shows the exact request (method, path, If-Match, body). Approve, deny
  with a reason, or type "wait, use Room B" while it waits. Deletes need you to type `delete`. Sign in as
  carol (attendee) and the same request fails with 403 and is reported as not applied. Without
  `LLM_API_KEY` the server uses a deterministic planner for a few command shapes; with
  `LLM_API_KEY` / `LLM_MODEL` set for `make up` it uses the Messages API.

Demo logins (password `events-demo-pass`):

| user | Spring Forward Summit (NYC) | Clocks Back Conference (London) | Community Meetup |
|---|---|---|---|
| alice@example.com | admin | attendee | admin |
| bob@example.com | contributor | admin | — |
| carol@example.com | attendee | contributor | attendee |

```sh
# log in through Kratos' native API flow and call the API
FLOW=$(curl -s localhost:4433/self-service/login/api | jq -r .id)
TOKEN=$(curl -s -XPOST "localhost:4433/self-service/login?flow=$FLOW" -H 'content-type: application/json' \
  -d '{"method":"password","identifier":"carol@example.com","password":"events-demo-pass"}' | jq -r .session_token)
curl -s localhost:8080/events -H "X-Session-Token: $TOKEN" | jq '.items[] | {title, my_role, timezone, starts_at_local}'
```

Guided tour of the running API (roles, redaction, DST, conflicts, ETags, idempotency, audit): `./scripts/demo.sh`.

Agent: `make agent-demo` runs the scripted scenarios (no key needed). `LLM_API_KEY=... LLM_MODEL=... make agent`
is interactive.

## Where each requirement is proven

| Requirement | Mechanism | Test |
|---|---|---|
| Contract honoured | Every request and response in every test is validated against `api/openapi.yaml` (kin-openapi); routes ↔ spec checked both ways; CI diffs the served spec | `testkit.Client.Do`, `TestRoutesMatchSpec` |
| One authz chokepoint, data-driven | `role_permissions` table; routes declare a permission; `authz.Respond` strips `perm:"..."` fields | `TestNewRoleIsDataOnly` |
| Attendee never sees roster or email | field tags on `Event.Members`, `Person.Email`, `Invitation.Email` | `TestAttendeeNeverSeesRosterOrEmails` |
| Roles per event | membership row per (event, user) | `TestRolesArePerEvent`, `TestContributorCannotChangeRoles` |
| Time zones and DST | `timex.ResolveLocal` rejects gap times (422) and ambiguous times (422 + both candidates) | `TestLocalTimesAcrossDST`, `timex` unit tests |
| Room / speaker double-booking | PG18 `UNIQUE (room_id, during WITHOUT OVERLAPS)` and the same on speakers | `TestRoomDoubleBookingRace` (25 concurrent), `TestSpeakerDoubleBookingRace` |
| Concurrent edits | `ETag` + `If-Match` (428 if missing), version predicate in the `UPDATE` | `TestConcurrentEditsAreDetected` (fails if the predicate is removed) |
| Query count independent of size | batched `= ANY($1)` loads; pgx tracer counts statements | `TestQueryCountIndependentOfResultSize` |
| Pagination under inserts | keyset cursors on `(starts_at, id)` / uuidv7 `id` | `TestKeysetPaginationStableUnderInserts`, `TestDeepPageUsesIndex` |
| Absent vs null | `httpx.Optional[T]` | `TestPatchAbsentVersusNull`, `TestOptionalDistinguishesAbsentNullValue` |
| Bulk invite retries / partial failure | `Idempotency-Key` + per-item outcomes + outbox, one transaction | `TestBulkInviteRetryDoesNotDoubleSend`, `...ConcurrentRetries`, `...PartialFailure` |
| Audit | triggers write before/after + actor; updates/deletes/truncate refused | `TestAuditIsAppendOnlyAndAttributed` |
| Recurring sessions | rule revisions + exceptions, expanded in local wall time | `TestSeriesKeepsLocalTimeAcrossDST`, `TestSeriesConflictNamesTheOccurrence` |
| Agent (CLI) | read-only client, injection surfacing, bounded loop | `internal/agent/agent_test.go` |
| **Track 3** | | |
| Types generated from the spec | `openapi-typescript` → `web/src/api/schema.gen.ts`; `make test` fails if it is stale | `npm run gen:check` |
| Errors the client can act on | 409 `details.free_rooms`, 412 `details.current` + `current_etag` | `TestRoomConflictSuggestsFreeRooms`, `TestStaleEditReturnsTheCurrentSession` |
| Optimistic move, honest recovery | drafts overlaid on server rows; rejection keeps the attempt as a ghost | `web/src/features/schedule/model.test.ts` |
| Conflicts / dependencies visible | predicted clashes while dragging; dependency edges by instant | `model.test.ts`, `TestDependenciesRejectCyclesAndRoundTrip` |
| 50k without loading them all | keyset both directions + virtual list; position in the URL | `TestInvitationPagingBothWaysWithFilters` |
| Agent writes need approval (gate on the server) | stored requests sent only on a decision; `If-Match` pinned | `TestAgentApprovedWriteHappensOnlyAfterApproval` (asserts call order) |
| Denial, interruption, multi-write preview, delete confirmation | | `TestAgentDenied…`, `TestAgentDoesNotRepeatADeniedChange`, `TestAgentInterruptionIsAbsorbedNotRestarted`, `TestAgentMultiWriteIsPreviewedWhole`, `TestAgentDestructiveNeedsTypedConfirmation` |
| Acts as the user; conflict recovery; budget; injection; cancel | | `TestAgentActsWithTheUsersOwnPermissions`, `TestAgentRecoversFromRoomConflict`, `TestAgentBudgetExhaustionIsReported`, `TestAgentSurfacesInjectionInEventData`, `TestAgentCancelWhileAwaitingApprovalAppliesNothing` |
| Streaming / approval state survives reconnects | client state derived from the log; SSE parser | `web/src/features/agent/log.test.ts` |

## Layout

```
api/openapi.yaml        the contract (served at /openapi.yaml)
migrations/             SQL migrations (embedded, applied on server start)
cmd/server              HTTP API          cmd/seed   data generator          cmd/agent   text agent
internal/app            handlers + SQL    internal/authz  policy + redaction  internal/authn  Kratos session check
internal/timex          local time ↔ instant, DST-safe                         internal/httpx  Optional[T], problems
internal/agent          CLI agent loop, tools, scripted scenarios              internal/testkit  in-process server + contract client
internal/copilot        server-side agent runs: approval gate, run log, offline planner
web/                    React client: src/router.tsx (routes, loaders, search params), src/features/{schedule,invitations,agent}
deploy/                 Kratos config, Postgres init
```
