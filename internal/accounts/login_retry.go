package accounts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const (
	loginRetryReset    = 30 * time.Minute
	maxLoginFailures   = 10
	loginAttemptsQuery = `SELECT failures, last_failed_ns FROM login_attempts WHERE id_digest = ?`
)

var errRegisteredDuringLogin = errors.New("account registered during password verification")

// RetryAfterError gives the remaining cooldown in whole seconds for HTTP.
type RetryAfterError struct{ Seconds int }

func (e *RetryAfterError) Error() string {
	return fmt.Sprintf("retry login in %d seconds", e.Seconds)
}

func loginDelay(failures int) time.Duration {
	if failures < 5 {
		return 0
	}
	if failures >= maxLoginFailures {
		return 15 * time.Minute
	}
	return (30 * time.Second) << (failures - 5)
}

func loginCooldown(failures int, elapsed time.Duration) error {
	wait := loginDelay(failures) - max(time.Duration(0), elapsed)
	if wait <= 0 {
		return nil
	}
	return &RetryAfterError{Seconds: int((wait + time.Second - 1) / time.Second)}
}

type loginAttemptReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// The same check runs before hashing and inside the transaction that records
// the result. A blocked request only reads the last verified failure.
func (s *Store) loginFailures(ctx context.Context, db loginAttemptReader, key []byte) (int, error) {
	var failures int
	var lastFailed int64
	err := db.QueryRowContext(ctx, loginAttemptsQuery, key).Scan(&failures, &lastFailed)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	// Waiting for the database connection may have crossed the deadline.
	elapsed := s.now().Sub(time.Unix(0, lastFailed))
	if elapsed >= loginRetryReset {
		return 0, nil
	}
	return failures, loginCooldown(failures, elapsed)
}

func (s *Store) recordLoginFailure(ctx context.Context, key []byte, checked User) error {
	// SQLite takes the write lock before the read, including across servers.
	// Concurrent verification can only count up to the first active cooldown.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if checked.ID == "" && checked.LoginID != "" {
		// A dummy hash describes an unregistered ID. Its result cannot
		// decide a sign-in to an account that was just created.
		var registered bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM users WHERE login_id = ?)", checked.LoginID).Scan(&registered); err != nil {
			return err
		}
		if registered {
			return errRegisteredDuringLogin
		}
	}
	failures, err := s.loginFailures(ctx, tx, key)
	if err != nil {
		return err
	}
	now := s.now()
	if _, err := tx.ExecContext(ctx, "DELETE FROM login_attempts WHERE last_failed_ns <= ?",
		now.Add(-loginRetryReset).UnixNano()); err != nil {
		return err
	}
	failures = min(failures+1, maxLoginFailures)
	if _, err := tx.ExecContext(ctx, `INSERT INTO login_attempts (id_digest, failures, last_failed_ns)
		VALUES (?, ?, ?) ON CONFLICT(id_digest) DO UPDATE SET
		failures = excluded.failures, last_failed_ns = excluded.last_failed_ns`, key, failures, now.UnixNano()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := loginCooldown(failures, s.now().Sub(now)); err != nil {
		return err
	}
	return ErrInvalidLogin
}
