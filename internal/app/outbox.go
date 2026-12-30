package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/jmoiron/sqlx"
)

// Mailer delivers one message. Implementations must treat dedupeKey as an
// idempotency key with the provider, which turns the dispatcher's
// at-least-once delivery into effectively-once.
type Mailer interface {
	Send(ctx context.Context, dedupeKey string, payload json.RawMessage) error
}

// LogMailer stands in for a real provider.
type LogMailer struct{}

// Send logs the message.
func (LogMailer) Send(ctx context.Context, dedupeKey string, payload json.RawMessage) error {
	slog.InfoContext(ctx, "send email", "dedupe_key", dedupeKey, "payload", string(payload))
	return nil
}

// DispatchOutbox sends pending outbox rows until ctx is cancelled.
// Rows are claimed with FOR UPDATE SKIP LOCKED so several replicas can run it.
// A crash between Send and COMMIT re-sends that row: at-least-once.
func DispatchOutbox(ctx context.Context, db *sqlx.DB, m Mailer, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if _, err := DispatchOnce(ctx, db, m, 100); err != nil && ctx.Err() == nil {
			slog.Error("outbox dispatch", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// DispatchOnce sends up to limit pending messages and returns how many were sent.
func DispatchOnce(ctx context.Context, db *sqlx.DB, m Mailer, limit int) (int, error) {
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	type row struct {
		ID        int64           `db:"id"`
		DedupeKey string          `db:"dedupe_key"`
		Payload   json.RawMessage `db:"payload"`
	}
	var rows []row
	if err := tx.SelectContext(ctx, &rows, `SELECT id, dedupe_key, payload FROM outbox
		WHERE sent_at IS NULL ORDER BY id LIMIT $1 FOR UPDATE SKIP LOCKED`, limit); err != nil {
		return 0, err
	}
	sent := 0
	for _, r := range rows {
		if err := m.Send(ctx, r.DedupeKey, r.Payload); err != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE outbox SET attempts = attempts + 1 WHERE id = $1`, r.ID); err != nil {
				return sent, err
			}
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE outbox SET sent_at = now(), attempts = attempts + 1 WHERE id = $1`, r.ID); err != nil {
			return sent, err
		}
		sent++
	}
	return sent, tx.Commit()
}
