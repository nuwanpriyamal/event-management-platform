package app

import (
	"context"
	"sort"

	"github.com/jmoiron/sqlx"
)

// lockBookables makes concurrent writes that book the same room or speaker
// take turns, by taking a transaction-scoped advisory lock per room and per
// speaker, always in the same (sorted) order.
//
// It is not what prevents double-booking: the temporal UNIQUE constraints do
// that, and would still refuse an overlap without these locks. What it
// prevents is a deadlock. With WITHOUT OVERLAPS, each inserter writes its row
// and then waits for any other in-flight overlapping row; three requests for
// the same speaker can end up each waiting on another, and Postgres aborts
// one with 40P01 (a 500 for that user). Retrying doesn't help: the same
// requests form the same cycle again. Queuing them means the first commits
// and each next one sees a committed overlap and gets a clean 409.
func lockBookables(ctx context.Context, tx *sqlx.Tx, roomID *string, speakerIDs []string) error {
	keys := []string{}
	if roomID != nil && *roomID != "" {
		keys = append(keys, "room:"+*roomID)
	}
	seen := map[string]bool{}
	for _, s := range speakerIDs {
		if !seen[s] {
			seen[s] = true
			keys = append(keys, "speaker:"+s)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, k); err != nil {
			return err
		}
	}
	return nil
}

// currentSpeakers lists a session's speakers, whose bookings move with it.
func currentSpeakers(ctx context.Context, tx *sqlx.Tx, sessionID string) ([]string, error) {
	var ids []string
	err := tx.SelectContext(ctx, &ids, `SELECT user_id FROM session_speakers WHERE session_id = $1`, sessionID)
	return ids, err
}
