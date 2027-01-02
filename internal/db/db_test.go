package db

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

// Two transactions that each lock one row and then want the other's row
// deadlock; Postgres aborts one of them. InTx must retry the victim so both
// calls succeed instead of one returning "deadlock detected".
func TestInTxRetriesDeadlockVictim(t *testing.T) {
	admin := os.Getenv("TEST_DATABASE_ADMIN_URL")
	if admin == "" {
		admin = "postgres://postgres:postgres@localhost:55432/postgres?sslmode=disable"
	}
	ctx := context.Background()
	a, err := Open(ctx, admin)
	if err != nil {
		t.Skipf("no database: %v", err)
	}
	defer a.Close()
	name := "dl_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	if _, err := a.Exec("CREATE DATABASE " + name); err != nil {
		t.Fatal(err)
	}
	defer a.Exec("DROP DATABASE " + name + " WITH (FORCE)")
	d, err := Open(ctx, strings.Replace(admin, "/postgres?", "/"+name+"?", 1))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec(`CREATE TABLE t (id int PRIMARY KEY, n int); INSERT INTO t VALUES (1, 0), (2, 0)`); err != nil {
		t.Fatal(err)
	}

	// Both transactions take their first lock before either takes its second: a guaranteed cycle.
	var firstLocks sync.WaitGroup
	firstLocks.Add(2)
	attempts := make([]int, 2)
	work := func(i, first, second int) error {
		return InTx(ctx, d, uuid.NewString(), func(tx *sqlx.Tx) error {
			attempts[i]++
			if _, err := tx.Exec(`UPDATE t SET n = n + 1 WHERE id = $1`, first); err != nil {
				return err
			}
			if attempts[i] == 1 {
				firstLocks.Done()
				firstLocks.Wait()
			}
			_, err := tx.Exec(`UPDATE t SET n = n + 1 WHERE id = $1`, second)
			return err
		})
	}
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i, order := range [][2]int{{1, 2}, {2, 1}} {
		wg.Add(1)
		go func(i int, o [2]int) { defer wg.Done(); errs[i] = work(i, o[0], o[1]) }(i, order)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("transaction %d: %v", i, err)
		}
	}
	if attempts[0]+attempts[1] < 3 {
		t.Fatalf("expected a deadlock and a retry, attempts = %v", attempts)
	}
	var total int
	if err := d.Get(&total, `SELECT sum(n) FROM t`); err != nil {
		t.Fatal(err)
	}
	if total != 4 {
		t.Fatalf("each transaction should apply exactly once: sum = %d", total)
	}
}

func TestIsRetryable(t *testing.T) {
	if IsRetryable(errors.New("plain")) || IsRetryable(fmt.Errorf("wrapped: %w", errors.New("x"))) {
		t.Fatal("non-Postgres errors are not retryable")
	}
}
