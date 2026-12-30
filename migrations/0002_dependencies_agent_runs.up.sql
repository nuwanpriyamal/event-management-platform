-- Session dependencies: "B depends on A" means B should start after A ends.
-- A soft constraint: the schedule may violate it (the UI shows the violation),
-- unlike room/speaker overlap which the database refuses.
CREATE TABLE session_dependencies (
    session_id    uuid NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    depends_on_id uuid NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    event_id      uuid NOT NULL REFERENCES events (id) ON DELETE CASCADE,
    PRIMARY KEY (session_id, depends_on_id),
    CHECK (session_id <> depends_on_id)
);
CREATE INDEX session_dependencies_on ON session_dependencies (depends_on_id);

CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON session_dependencies
    FOR EACH ROW EXECUTE FUNCTION audit_row('session_id', 'depends_on_id');

-- Email prefix search on invitations, used with the keyset cursor.
CREATE INDEX invitations_event_email_prefix ON invitations (event_id, lower(email) text_pattern_ops);

-- Agent runs: the server-side loop and its append-only event log. The log is
-- what the UI streams and what lets a user reconstruct a session afterwards.
CREATE TABLE agent_runs (
    id         uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    event_id   uuid REFERENCES events (id) ON DELETE SET NULL,
    status     text NOT NULL DEFAULT 'running'
               CHECK (status IN ('running', 'awaiting_approval', 'completed', 'failed', 'cancelled', 'budget_exhausted')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX agent_runs_user ON agent_runs (user_id, id);

CREATE TABLE agent_events (
    run_id uuid NOT NULL REFERENCES agent_runs (id) ON DELETE CASCADE,
    seq    integer NOT NULL,
    type   text NOT NULL,
    data   jsonb NOT NULL,
    at     timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (run_id, seq)
);
