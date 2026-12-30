# ADR 0001: Scheduling invariants are database constraints

## Decision

"A room / speaker cannot be double-booked" is enforced by PostgreSQL 18 temporal constraints:

```sql
CONSTRAINT sessions_room_no_overlap   UNIQUE (room_id, during WITHOUT OVERLAPS)
CONSTRAINT session_speakers_no_overlap UNIQUE (user_id, during WITHOUT OVERLAPS)
```

`during` is a generated `tstzrange(starts_at, ends_at, '[)')` (half-open, so back-to-back sessions are fine).
Speaker rows copy the session's range; a trigger keeps it in sync when a session moves. Recurring
occurrences are materialised as ordinary sessions so they are covered by the same constraints.
The API maps the violation to `409 room_conflict` / `speaker_conflict` and lists the blocking sessions.

## Rejected alternatives

- **Check-then-insert in the application** (`SELECT ... overlapping; if none INSERT`). Two requests both see
  "free" and both insert. Fixing it needs a lock or SERIALIZABLE, i.e. a second mechanism to get right.
- **SERIALIZABLE isolation + retry loop.** Correct, but every write path must remember to retry, and
  the invariant lives in code paths rather than the schema (seed scripts, migrations and psql bypass it).
- **Advisory lock per room.** Works for rooms, but speakers cut across rooms and events, so you lock per
  speaker too and must take locks in a consistent order.
- **`EXCLUDE USING gist (room_id WITH =, during WITH &&)`** (pre-18 idiom). Equivalent semantics;
  PG18's `WITHOUT OVERLAPS` states the intent directly and is what the brief hinted at.

## Why

The constraint is checked by the index at insert/update time under any isolation level, for every
writer. The race test (`TestRoomDoubleBookingRace`, 25 concurrent overlapping inserts) has no
application check to race past. Cost: conflict *details* require a follow-up read after the failure,
and that read is best-effort (it can miss a conflicting row that is deleted meanwhile).
