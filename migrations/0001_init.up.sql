-- Core schema. Requires PostgreSQL 18 (uuidv7(), temporal WITHOUT OVERLAPS constraints).
CREATE EXTENSION IF NOT EXISTS btree_gist;

-- ---------------------------------------------------------------------------
-- People
-- ---------------------------------------------------------------------------
CREATE TABLE users (
    id           uuid PRIMARY KEY DEFAULT uuidv7(),
    email        text NOT NULL CHECK (position('@' IN email) > 1),
    display_name text NOT NULL,
    identity_id  uuid UNIQUE, -- Ory Kratos identity, set on first login
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX users_email_key ON users (lower(email));

-- ---------------------------------------------------------------------------
-- Authorization policy: data, not code. Adding a role = inserting rows.
-- ---------------------------------------------------------------------------
CREATE TABLE roles (
    name        text PRIMARY KEY,
    description text NOT NULL
);

CREATE TABLE permissions (
    name        text PRIMARY KEY,
    description text NOT NULL
);

CREATE TABLE role_permissions (
    role       text NOT NULL REFERENCES roles (name) ON DELETE CASCADE,
    permission text NOT NULL REFERENCES permissions (name) ON DELETE CASCADE,
    PRIMARY KEY (role, permission)
);

INSERT INTO roles (name, description) VALUES
    ('admin',       'Full control: members, schedule, settings'),
    ('contributor', 'Manages sessions and rooms, invites attendees, cannot change roles'),
    ('attendee',    'Reads the event and its sessions');

INSERT INTO permissions (name, description) VALUES
    ('event.read',                    'Read event details'),
    ('event.update',                  'Edit event details'),
    ('event.delete',                  'Delete the event'),
    ('member.read',                   'See the roster (who is a member, and their role)'),
    ('member.email.read',             'See email addresses of people'),
    ('member.manage',                 'Change roles and remove members'),
    ('room.read',                     'Read rooms'),
    ('room.write',                    'Create, edit and delete rooms'),
    ('session.read',                  'Read sessions'),
    ('session.write',                 'Create, edit and delete sessions and series'),
    ('invitation.read',               'List invitations'),
    ('invitation.create.attendee',    'Invite people as attendees'),
    ('invitation.create.contributor', 'Invite people as contributors'),
    ('invitation.create.admin',       'Invite people as admins'),
    ('audit.read',                    'Read the audit log');

INSERT INTO role_permissions (role, permission)
SELECT 'admin', name FROM permissions;

INSERT INTO role_permissions (role, permission) VALUES
    ('contributor', 'event.read'),
    ('contributor', 'member.read'),
    ('contributor', 'member.email.read'),
    ('contributor', 'room.read'),
    ('contributor', 'room.write'),
    ('contributor', 'session.read'),
    ('contributor', 'session.write'),
    ('contributor', 'invitation.read'),
    ('contributor', 'invitation.create.attendee'),
    ('attendee',    'event.read'),
    ('attendee',    'room.read'),
    ('attendee',    'session.read');

-- ---------------------------------------------------------------------------
-- Events, membership, rooms
-- ---------------------------------------------------------------------------
CREATE TABLE events (
    id          uuid PRIMARY KEY DEFAULT uuidv7(),
    title       text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    description text,
    timezone    text NOT NULL, -- IANA zone, validated by the API against the Go tz database
    starts_at   timestamptz NOT NULL,
    ends_at     timestamptz NOT NULL,
    created_by  uuid REFERENCES users (id) ON DELETE SET NULL,
    version     integer NOT NULL DEFAULT 1,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    CHECK (ends_at > starts_at)
);
CREATE INDEX events_starts_at_id ON events (starts_at, id);

CREATE TABLE event_members (
    event_id   uuid NOT NULL REFERENCES events (id) ON DELETE CASCADE,
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role       text NOT NULL REFERENCES roles (name),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (event_id, user_id)
);
CREATE INDEX event_members_user ON event_members (user_id, event_id);

CREATE TABLE rooms (
    id         uuid PRIMARY KEY DEFAULT uuidv7(),
    event_id   uuid NOT NULL REFERENCES events (id) ON DELETE CASCADE,
    name       text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    capacity   integer CHECK (capacity > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (event_id, name),
    UNIQUE (event_id, id) -- target of the composite FK from sessions
);

-- ---------------------------------------------------------------------------
-- Recurring series: a rule, its revisions (schedule history) and exceptions.
-- Occurrences are materialised into sessions so that the same temporal
-- constraints protect one-off and recurring sessions alike.
-- ---------------------------------------------------------------------------
CREATE TABLE session_series (
    id          uuid PRIMARY KEY DEFAULT uuidv7(),
    event_id    uuid NOT NULL REFERENCES events (id) ON DELETE CASCADE,
    title       text NOT NULL,
    created_by  uuid REFERENCES users (id) ON DELETE SET NULL,
    version     integer NOT NULL DEFAULT 1,
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (event_id, id)
);

-- Each revision applies from effective_from (event-local wall time) until the
-- next revision's effective_from. Rows are never updated: that is the history.
CREATE TABLE series_revisions (
    series_id      uuid NOT NULL REFERENCES session_series (id) ON DELETE CASCADE,
    revision       integer NOT NULL,
    effective_from timestamp NOT NULL,      -- local wall time in the event zone
    rrule          text NOT NULL,           -- RFC 5545 RRULE body, no DTSTART
    local_start    timestamp NOT NULL,      -- DTSTART as event-local wall time
    duration       interval NOT NULL CHECK (duration > interval '0'),
    room_id        uuid,
    title          text NOT NULL,
    description    text,
    changed_by     uuid REFERENCES users (id) ON DELETE SET NULL,
    changed_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (series_id, revision),
    UNIQUE (series_id, effective_from)
);

CREATE TABLE series_exceptions (
    series_id         uuid NOT NULL REFERENCES session_series (id) ON DELETE CASCADE,
    occurrence_local  timestamp NOT NULL,   -- the occurrence's original local start
    kind              text NOT NULL CHECK (kind IN ('cancelled', 'modified')),
    created_by        uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (series_id, occurrence_local)
);

-- ---------------------------------------------------------------------------
-- Sessions with double-booking prevention enforced by the database.
-- ---------------------------------------------------------------------------
CREATE TABLE sessions (
    id               uuid PRIMARY KEY DEFAULT uuidv7(),
    event_id         uuid NOT NULL REFERENCES events (id) ON DELETE CASCADE,
    room_id          uuid,
    series_id        uuid REFERENCES session_series (id) ON DELETE CASCADE,
    occurrence_local timestamp, -- original local start for series occurrences
    title            text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    description      text,
    starts_at        timestamptz NOT NULL,
    ends_at          timestamptz NOT NULL,
    during           tstzrange GENERATED ALWAYS AS (tstzrange(starts_at, ends_at, '[)')) STORED,
    version          integer NOT NULL DEFAULT 1,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    CHECK (ends_at > starts_at),
    CHECK ((series_id IS NULL) = (occurrence_local IS NULL)),
    -- a room belongs to the same event as the session
    FOREIGN KEY (event_id, room_id) REFERENCES rooms (event_id, id) ON DELETE SET NULL (room_id),
    -- PG18 temporal constraint: no two sessions in one room overlap in time
    CONSTRAINT sessions_room_no_overlap UNIQUE (room_id, during WITHOUT OVERLAPS),
    UNIQUE (series_id, occurrence_local)
);
CREATE INDEX sessions_event_start_id ON sessions (event_id, starts_at, id);

CREATE TABLE session_speakers (
    session_id uuid NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    event_id   uuid NOT NULL,
    during     tstzrange NOT NULL, -- copied from the session, kept in sync by trigger
    PRIMARY KEY (session_id, user_id),
    -- a speaker cannot be in two sessions at once (across all events)
    CONSTRAINT session_speakers_no_overlap UNIQUE (user_id, during WITHOUT OVERLAPS)
);
CREATE INDEX session_speakers_user ON session_speakers (user_id);

CREATE FUNCTION sync_speaker_during() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE session_speakers SET during = NEW.during WHERE session_id = NEW.id;
    RETURN NULL;
END $$;

CREATE TRIGGER sessions_sync_speakers
    AFTER UPDATE OF starts_at, ends_at ON sessions
    FOR EACH ROW WHEN (OLD.during IS DISTINCT FROM NEW.during)
    EXECUTE FUNCTION sync_speaker_during();

-- ---------------------------------------------------------------------------
-- Invitations, idempotency, outbox
-- ---------------------------------------------------------------------------
CREATE TABLE invitations (
    id           uuid PRIMARY KEY DEFAULT uuidv7(),
    event_id     uuid NOT NULL REFERENCES events (id) ON DELETE CASCADE,
    email        text NOT NULL CHECK (position('@' IN email) > 1),
    role         text NOT NULL REFERENCES roles (name),
    status       text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'accepted', 'revoked')),
    invited_by   uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    responded_at timestamptz
);
CREATE UNIQUE INDEX invitations_event_email ON invitations (event_id, lower(email));
CREATE INDEX invitations_event_id ON invitations (event_id, id);
CREATE INDEX invitations_email ON invitations (lower(email));

-- One row per (user, Idempotency-Key). The stored response is replayed on retry.
CREATE TABLE idempotency_keys (
    user_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    key          text NOT NULL CHECK (length(key) BETWEEN 8 AND 200),
    request_hash text NOT NULL,
    status_code  integer NOT NULL,
    response     jsonb NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, key)
);

-- Transactional outbox: the invitation email is enqueued in the same
-- transaction as the invitation. dedupe_key makes a second enqueue a no-op.
CREATE TABLE outbox (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind       text NOT NULL,
    dedupe_key text NOT NULL UNIQUE,
    payload    jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    sent_at    timestamptz,
    attempts   integer NOT NULL DEFAULT 0
);
CREATE INDEX outbox_unsent ON outbox (id) WHERE sent_at IS NULL;

-- ---------------------------------------------------------------------------
-- Audit: append-only, written by triggers so no code path can forget it.
-- The acting user comes from the transaction-local setting app.actor_id.
-- ---------------------------------------------------------------------------
CREATE TABLE audit_log (
    id        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at        timestamptz NOT NULL DEFAULT clock_timestamp(),
    actor_id  uuid, -- NULL = system (seed, migrations)
    event_id  uuid,
    entity    text NOT NULL,
    entity_id text NOT NULL,
    action    text NOT NULL CHECK (action IN ('insert', 'update', 'delete')),
    before    jsonb,
    after     jsonb
);
CREATE INDEX audit_log_event ON audit_log (event_id, id);

CREATE FUNCTION audit_row() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    b   jsonb := CASE WHEN TG_OP IN ('UPDATE', 'DELETE') THEN to_jsonb(OLD) END;
    a   jsonb := CASE WHEN TG_OP IN ('INSERT', 'UPDATE') THEN to_jsonb(NEW) END;
    r   jsonb := coalesce(a, b);
    eid text;
BEGIN
    IF TG_OP = 'UPDATE' AND b = a THEN
        RETURN NULL;
    END IF;
    -- TG_ARGV holds the key columns of the audited table
    SELECT string_agg(r ->> k, ':') INTO eid FROM unnest(TG_ARGV) AS k;
    INSERT INTO audit_log (actor_id, event_id, entity, entity_id, action, before, after)
    VALUES (
        nullif(current_setting('app.actor_id', true), '')::uuid,
        CASE WHEN TG_TABLE_NAME = 'events' THEN r ->> 'id' ELSE r ->> 'event_id' END::uuid,
        TG_TABLE_NAME, eid, lower(TG_OP), b, a);
    RETURN NULL;
END $$;

CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON events
    FOR EACH ROW EXECUTE FUNCTION audit_row('id');
CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON event_members
    FOR EACH ROW EXECUTE FUNCTION audit_row('event_id', 'user_id');
CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON rooms
    FOR EACH ROW EXECUTE FUNCTION audit_row('id');
CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON sessions
    FOR EACH ROW EXECUTE FUNCTION audit_row('id');
CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON session_speakers
    FOR EACH ROW EXECUTE FUNCTION audit_row('session_id', 'user_id');
CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON invitations
    FOR EACH ROW EXECUTE FUNCTION audit_row('id');
CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON session_series
    FOR EACH ROW EXECUTE FUNCTION audit_row('id');

CREATE FUNCTION audit_log_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'audit_log is append-only' USING ERRCODE = 'insufficient_privilege';
END $$;

CREATE TRIGGER audit_log_no_update BEFORE UPDATE OR DELETE ON audit_log
    FOR EACH ROW EXECUTE FUNCTION audit_log_immutable();
CREATE TRIGGER audit_log_no_truncate BEFORE TRUNCATE ON audit_log
    FOR EACH STATEMENT EXECUTE FUNCTION audit_log_immutable();
