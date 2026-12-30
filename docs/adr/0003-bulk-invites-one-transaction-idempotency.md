# ADR 0003: Bulk invites commit key, invitations, emails and response in one transaction

## Decision

`POST /events/{id}/invitations/bulk` requires an `Idempotency-Key`. In **one** transaction it:

1. claims `(user, key)` in `idempotency_keys` (`INSERT ... ON CONFLICT DO NOTHING`);
2. evaluates every item independently (valid email, known role, `invitation.create.<role>`, duplicate in
   request, already member, already invited via `UNIQUE (event_id, lower(email))`);
3. inserts the new invitations and, for each, an `outbox` row with `dedupe_key = invitation:<id>`;
4. stores the full per-item response on the key row; commits.

A retry with the same key replays the stored response (`Idempotent-Replayed: true`) and enqueues
nothing. The same key with a different body is `422 idempotency_key_reused`. A concurrent duplicate
blocks on the key row until the first commits, then replays. A crash before commit leaves nothing; there
is no state where emails are queued but the key is not recorded.

"Half-succeeded" therefore has one meaning: **some items were rejected, each with a stated reason**;
the others are committed. It never means "the server stopped part-way".

Email delivery is a separate step: a dispatcher claims outbox rows with `FOR UPDATE SKIP LOCKED`, sends,
and marks them sent. That is at-least-once (a crash after send, before commit, re-sends); passing
`dedupe_key` to the mail provider as its idempotency key makes it effectively once.

## Rejected alternatives

- **Commit per item.** A crash mid-batch leaves some invitations without a stored response; the retry
  must then be correct against partial state. It can be (the unique index makes inserts idempotent),
  but the *response* to the retry would differ from the original, and emails would need separate dedup.
- **All-or-nothing batch.** One bad address blocks 499 good ones; callers would have to pre-validate.
- **Send email inside the request.** A rollback after sending is an email for an invitation that does not exist.

## Why

Putting the key, the effects and the answer in the same commit makes "retry" and "replay" the same
operation. Costs: a 500-item batch holds one transaction for its duration (bounded by the 500 cap),
and keys are kept forever (a TTL sweep is listed in TRADEOFFS).
