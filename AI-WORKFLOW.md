# AI workflow

## Tools

- **Claude Code** (Anthropic's CLI coding agent) wrote most of the code, tests and docs in this repo.
- **git-ai** was installed before the first file was written. AI attribution is in git notes
  (`git log --show-notes=ai`, `git ai stats`).
- Docker Desktop, the Postgres 18 / Kratos images, `psql` against a throwaway container to check the schema.

## Planning

1. Read the brief and listed what was ambiguous: is a speaker a user? is an invitation a membership?
   what should the second writer see? Where the brief didn't say, I made a documented assumption (TRADEOFFS.md)
   instead of blocking.
2. Wrote `PLAN.md` first: one line per decision (track, constraint mechanism, concurrency mechanism,
   pagination, idempotency, auth), so every later prompt had a fixed reference.
3. Built bottom-up and checked each layer against the real thing before building on it. The schema was
   applied to a scratch Postgres 18 container and probed by hand (an overlapping insert fails with
   `23P01`, back-to-back succeeds, `UPDATE audit_log` raises, `RETURNING old.*, new.*` works) before any Go was written.
4. Ran the stack, seeded it, and poked it with curl as each demo user (attendee body has no `@`,
   series stays at 09:00 local across 8 March) before writing the tests that pin those behaviours.

## What I drove vs. delegated

| Driven (decided, reviewed line by line) | Delegated (generated, then checked) |
|---|---|
| Choice of mechanisms: temporal constraints, version predicate, keyset cursors, one-transaction idempotency, trigger audit | Handler boilerplate, SQL for list/filter endpoints |
| What "correct" means for DST (reject gap/ambiguous for one-offs; RFC 5545 for rules) | OpenAPI document, kept in sync by the contract tests |
| Which tests prove each requirement, and checking that they fail when the guard is removed | Seed generator, Kratos config, Dockerfile/compose |
| Authz design (permission table + field tags + single `Respond`) | The agent's HTTP plumbing and scripted scenarios |

## Where the AI produced wrong code

### 1. Race tests that passed with the protection removed (the important one)

The generated concurrency tests looked right: ten goroutines released together, each sending
`PATCH` with the same `If-Match`, asserting exactly one `200` and nine `412`. They passed.

**How I caught it:** I mutation-tested the guards. I deleted the version predicate from the session
`UPDATE ... WHERE id = $1 AND version = $2`, and separately deleted the `FOR UPDATE` that serialises
last-admin checks, and reran the tests. **Both still passed.** The early read-then-compare in the
handler was answering correctly, because the requests weren't really overlapping. The window
between a transaction's read and its write is under a millisecond, so "concurrent" requests ran
nearly one after another. The tests would have passed against the bug they were written to catch.

**What I did:** added a test-only `App.RaceHook(point)` (nil in production) at the read→write boundary.
A barrier in the test holds every request there until all have arrived, which forces the interleaving.
With the guards removed, the tests now fail: `want 1x200 9x412, got map[200:10]` and
`admins left = 0`. With the guards in place they pass. The handler now also says outright that
the early version comparison only produces a friendlier error, and that the `UPDATE` predicate is the
actual guarantee. Commit `2214cd9`.

### 2. A conflict response with nothing in it

The 409 for a room conflict was meant to list the blocking sessions so a client can act. The generated
code scanned the lookup into a struct with no `db` tags (sqlx maps `SessionID` to `sessionid`, not
`session_id`), **and** discarded the error with `_ =`. The result was a correct status with an empty
`conflicts` list, and no error anywhere. A test indexing into `details.conflicts` panicked on `nil`.
Fixed with tags, a non-nil empty slice, and logging the lookup error instead of dropping it.

### 3. Smaller ones, caught in review or from output

- Batched relation loads inside a write transaction went to the connection pool instead of the transaction,
  so a just-created session's speakers came back empty. Caught reading the diff; the loader now takes a
  `QueryerContext`.
- The seed printed `invitations=49000`. An early `continue` for the series event also skipped its invitations.
- Exception lookup used `time.Time` as a map key. Equality there includes the `*Location` pointer,
  so values from pgx and from the rrule library would never match. Switched the key to the formatted wall time.
- A hand-rolled `contains` helper in a test, re-implementing `strings.Contains`.

## How I'd use it differently next time

Ask for the mutation check alongside every concurrency test ("and show me it fails without the guard"),
instead of finding the gap afterwards. A green race test is only evidence if it can go red.
