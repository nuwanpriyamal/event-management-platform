# Design

## Components

```mermaid
flowchart LR
    subgraph clients[Clients]
        cli[curl / tests]
        agent[cmd/agent<br/>read-only agent loop]
        subgraph web[web/ - React SPA, nginx :3000]
            routes[TanStack Router<br/>loaders + zod search params]
            cache[TanStack Query cache<br/>keys: event → sessions/rooms/invitations]
            sched[week schedule<br/>drafts overlaid on server rows]
            inv[invitations<br/>virtualised, keyset both ways]
            hitl[agent panel<br/>log → state, approval card]
            gen[schema.gen.ts<br/>generated from openapi.yaml]
        end
    end

    subgraph kratosbox[Ory Kratos]
        kpub[public API :4433<br/>login flow, /sessions/whoami]
        kadm[admin API :4434<br/>identities]
    end

    subgraph api[cmd/server - Go API :8080]
        direction TB
        router[chi router<br/>route → permission table]
        authn[authn.Kratos<br/>token → user, 30s cache]
        scope[authz.EventScope<br/>membership → Grant]
        handlers[app handlers<br/>events, sessions, series,<br/>members, rooms, invitations, audit]
        respond[authz.Respond<br/>strips perm-tagged fields]
        timex[timex<br/>wall time ↔ instant,<br/>rejects DST gaps/overlaps]
        outbox[outbox dispatcher<br/>FOR UPDATE SKIP LOCKED]
        copilot[copilot.Manager<br/>agent loop per run;<br/>writes = stored requests,<br/>sent only on a user decision]
        router --> authn --> scope --> handlers --> respond
        handlers --> timex
        router --> copilot
    end

    subgraph pg[PostgreSQL 18]
        tables[(app schema)]
        cons{{temporal UNIQUE ... WITHOUT OVERLAPS<br/>room & speaker}}
        trig{{audit triggers<br/>append-only audit_log}}
        tables --- cons
        tables --- trig
    end

    llm[(LLM provider<br/>Messages API)]
    mail[(mail provider)]

    cli -- X-Session-Token --> router
    web -- /api/* same origin --> router
    web -- /kratos/* login --> kpub
    hitl -- SSE /agent/runs/id/stream?after=seq --> router
    copilot -- HTTP as the user, own token --> router
    copilot -. tool use, optional .-> llm
    agent -- GET only, user's token --> router
    agent -. tool use .-> llm
    cli -- login --> kpub
    agent -- login --> kpub
    authn -- whoami --> kpub
    handlers -- sqlx/pgx, goqu --> tables
    outbox --> tables
    outbox -. dedupe_key .-> mail
    seed[cmd/seed<br/>COPY bulk + API for series] --> tables
    seed --> kadm
```

Request path for a write, e.g. `PATCH /events/{e}/sessions/{s}`:
`authn` (who) → `EventScope` (role on *this* event → permission set) → `Require("session.write")` →
handler: one transaction that sets `app.actor_id`, reads, checks `If-Match`, `UPDATE ... WHERE version = $v`,
syncs speakers (trigger), records a series exception if it is an occurrence → constraint violations map to 409
→ `Respond` redacts per permission → audit rows were written by triggers in the same transaction.

Agent write path (Track 3): the model proposes `update_session` → `copilot.prepare` turns it into the exact
HTTP request (method, path, `If-Match` read now, body) → stored in `agent_events` as `approval_required` and
streamed → the loop blocks on its inbox → only `POST /agent/runs/{id}/decisions` (the user) releases it →
the stored request is sent with the user's token → the result is logged. A message sent meanwhile
supersedes the proposal; the model replans with it.

Optimistic move (Track 3): drop → draft `saving` overlaid at the target → `PATCH` with `If-Match` →
200: the returned row replaces the cached one, draft removed, `["event", id, "sessions"]` invalidated →
409: session shown where the server has it, ghost at the attempt, `details.free_rooms` offered →
412: `details.current` replaces the cached row, "re-apply my move on their version" uses its ETag.

## Data model

```mermaid
erDiagram
    users ||--o{ event_members : "is member"
    events ||--o{ event_members : has
    roles ||--o{ event_members : "role of"
    roles ||--o{ role_permissions : grants
    permissions ||--o{ role_permissions : "granted by"
    events ||--o{ rooms : has
    events ||--o{ sessions : schedules
    rooms |o--o{ sessions : "booked in"
    sessions ||--o{ session_speakers : "spoken at by"
    users ||--o{ session_speakers : speaks
    events ||--o{ session_series : has
    session_series ||--|{ series_revisions : "history of rules"
    session_series ||--o{ series_exceptions : overrides
    session_series |o--o{ sessions : "materialises"
    events ||--o{ invitations : has
    users ||--o{ idempotency_keys : "owns"
    invitations ||--o| outbox : "email queued"
    events ||--o{ audit_log : "changes recorded"
    sessions ||--o{ session_dependencies : "depends on"
    users ||--o{ agent_runs : starts
    agent_runs ||--|{ agent_events : "append-only log"

    users {
        uuid id PK "uuidv7()"
        text email UK "lower(email)"
        uuid identity_id UK "Kratos"
    }
    events {
        uuid id PK
        text timezone "IANA"
        timestamptz starts_at
        timestamptz ends_at
        int version
    }
    event_members {
        uuid event_id PK
        uuid user_id PK
        text role FK
    }
    role_permissions {
        text role PK
        text permission PK
    }
    rooms {
        uuid id PK
        uuid event_id FK
        text name
    }
    sessions {
        uuid id PK
        uuid event_id FK
        uuid room_id "FK (event_id, room_id)"
        tstzrange during "generated; UNIQUE(room_id, during WITHOUT OVERLAPS)"
        uuid series_id
        timestamp occurrence_local
        int version
    }
    session_speakers {
        uuid session_id PK
        uuid user_id PK
        tstzrange during "UNIQUE(user_id, during WITHOUT OVERLAPS)"
    }
    session_series {
        uuid id PK
        uuid event_id FK
        int version
    }
    series_revisions {
        uuid series_id PK
        int revision PK
        timestamp effective_from "local wall time"
        text rrule
        timestamp local_start
        interval duration
    }
    series_exceptions {
        uuid series_id PK
        timestamp occurrence_local PK
        text kind "cancelled | modified"
    }
    invitations {
        uuid id PK "uuidv7 = keyset order"
        uuid event_id FK
        text email "UNIQUE(event_id, lower(email))"
        text role
        text status
    }
    idempotency_keys {
        uuid user_id PK
        text key PK
        text request_hash
        jsonb response
    }
    outbox {
        bigint id PK
        text dedupe_key UK
        jsonb payload
        timestamptz sent_at
    }
    session_dependencies {
        uuid session_id PK
        uuid depends_on_id PK "cycle-checked; soft (shown, not refused)"
    }
    agent_runs {
        uuid id PK
        uuid user_id FK
        text status
    }
    agent_events {
        uuid run_id PK
        int seq PK "client resumes with ?after=seq"
        text type
        jsonb data
    }
    audit_log {
        bigint id PK
        uuid actor_id
        uuid event_id
        text entity
        text action
        jsonb before
        jsonb after
    }
```

Time is stored as `timestamptz` (instants). The event's IANA zone is the only source of local meaning;
series rules are stored as **local wall time** (`timestamp` without zone) because "every Tuesday 09:00"
is a wall-clock statement and must not drift across DST.
