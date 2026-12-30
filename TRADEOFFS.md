# Tradeoffs

## Track

**Backend (Track 1)**, going further on **recurring sessions stored as rules with exceptions and
schedule history**. Recurrence sits on top of the two things the foundation already had to get right
(local time across DST, and conflict constraints), so the extra depth tests those rather than adding
a separate subsystem. The other two options (caching + rate limiting with a two-version schema change;
webhooks with stated delivery guarantees) would each have needed new infrastructure for a smaller
share of the correctness story.

## Decisions the track called for

| Question | Answer here |
|---|---|
| How is double-booking prevented? | PG18 `UNIQUE (..., during WITHOUT OVERLAPS)` on rooms and on speakers; no app-level check (ADR 0001). |
| What does the second concurrent editor see? | `412 version_mismatch` with the current version. A write without `If-Match` is `428`, not "last write wins". |
| How do you count queries? | A pgx `QueryTracer` increments a counter carried in the request context; the test compares 3 vs 120 rows. |
| What is a page boundary? | The sort key of the last row (`(starts_at, id)`, or the uuidv7 `id`). Rows inserted behind the cursor never shift later pages. |
| Absent vs null | `Optional[T]` (Set/Null/Value). Non-nullable fields reject `null` with 422; unknown fields are 400. |
| Bulk invite retried | Same `Idempotency-Key` → stored response replayed, nothing re-sent. Same key, other body → 422. |
| Bulk invite half-succeeds | Items are independent; every item gets a status (`created`, `already_invited`, `already_member`, `duplicate_in_request`, `invalid`, `forbidden`). The batch itself is atomic: a crash commits nothing (ADR 0003). |
| Email delivery guarantee | Transactional outbox, at-least-once dispatch, provider idempotency key = `invitation:<id>`. |
| Audit | Row triggers on every audited table write before/after JSON and the actor from `app.actor_id`, in the writer's transaction. `UPDATE`/`DELETE`/`TRUNCATE` on `audit_log` raise. |
| Wall time in a DST gap / overlap (one-off session) | 422 `nonexistent_local_time` / `ambiguous_local_time` (with both candidate offsets). Never guessed. |
| Wall time in a DST gap / overlap (rule occurrence) | RFC 5545: gap → shifted forward by the gap; overlap → first instant. A rule can't be asked which instant it meant. |
| "This and following" edits | A new revision effective from a local date-time. Earlier occurrences and the old rule stay (history). Cancelled and manually-moved occurrences are kept as exceptions and survive regeneration. |

## What I cut, and why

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
- **The agent** is read-only and thin: four tools, a 6-call budget, a scripted model for tests. Its
  defence against injected instructions is structural (there is no write path), not the prompt.
- **Load testing.** The scale claims are shown by query counts and an `EXPLAIN` on the deep-page query,
  not by a benchmark over the seeded 50k rows.

## What two more weeks would buy

1. App role without DDL/UPDATE on `audit_log`; the membership re-check inside write transactions.
2. A k6/vegeta run against the seeded data: p99 for deep pages, and conflict rates under real contention.
3. Series: speakers per series, stable occurrence ids (update in place when only the time changes), restore endpoint.
4. Generate the Go request/response types from the spec (oapi-codegen) so drift fails compilation instead of tests.
5. Webhooks on top of the outbox (it already has the right shape): per-subscriber cursors and signed payloads.
6. Agent write actions behind a server-enforced approval step, plus a preview endpoint that runs the write in a
   rolled-back transaction, so approvals show the real outcome.
