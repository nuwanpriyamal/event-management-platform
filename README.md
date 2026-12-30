# Event Management Platform

Go · REST/JSON · OpenAPI 3 · goqu · sqlx + pgx · **PostgreSQL 18** · SQL migrations · Ory Kratos

Track: **Backend** (data correctness under load), going further on **recurring sessions**.
See [TRADEOFFS.md](TRADEOFFS.md), [AI-WORKFLOW.md](AI-WORKFLOW.md), [docs/design.md](docs/design.md) and [docs/adr](docs/adr).

## Run it

```sh
make up && make seed && make test
```

Needs only Docker. `make up` starts Postgres 18, Kratos and the API (port 8080) and waits until healthy.
`make seed` loads 50 events, 5,000 users and 50,000 invitations. `make test` runs the suite in a container
against the running stack. `make down` removes everything, including volumes.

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
| Agent | read-only client, injection surfacing, bounded loop | `internal/agent/agent_test.go` |

## Layout

```
api/openapi.yaml        the contract (served at /openapi.yaml)
migrations/             SQL migrations (embedded, applied on server start)
cmd/server              HTTP API          cmd/seed   data generator          cmd/agent   text agent
internal/app            handlers + SQL    internal/authz  policy + redaction  internal/authn  Kratos session check
internal/timex          local time ↔ instant, DST-safe                         internal/httpx  Optional[T], problems
internal/agent          agent loop, tools, scripted scenarios                  internal/testkit  in-process server + contract client
deploy/                 Kratos config, Postgres init
```
