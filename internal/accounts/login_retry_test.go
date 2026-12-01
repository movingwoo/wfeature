package accounts

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

const retryPassword = "fixture password"

func retryStore(t *testing.T, path string, now *time.Time) *Store {
	t.Helper()
	store := openStore(t, path)
	store.now = func() time.Time { return *now }
	return store
}

// The persisted iteration count belongs to each account. A one-round fixture
// exercises actual password verification while keeping the clock tests fast.
func createRetryUser(t *testing.T, store *Store, id string) {
	t.Helper()
	h := passwordHash{name: algorithm, iterations: 1, salt: make([]byte, saltBytes)}
	key, err := store.derive(t.Context(), retryPassword, h, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO users (id, login_id, algorithm, iterations, salt, password_hash) VALUES (?, ?, ?, ?, ?, ?)`,
		randomHex(16), id, h.name, h.iterations, h.salt, key); err != nil {
		t.Fatal(err)
	}
}

func wantInvalidLogin(t *testing.T, store *Store, id string) {
	t.Helper()
	login, err := store.Login(t.Context(), id, "incorrect password")
	var delay *RetryAfterError
	if login.Token != "" || !errors.Is(err, ErrInvalidLogin) || errors.As(err, &delay) {
		t.Fatalf("login for %q: got token present %t, error %v; want invalid credentials", id, login.Token != "", err)
	}
}

func wantLoginDelay(t *testing.T, store *Store, id, password string, seconds int) {
	t.Helper()
	login, err := store.Login(t.Context(), id, password)
	var delay *RetryAfterError
	if login.Token != "" || !errors.As(err, &delay) || delay.Seconds != seconds {
		t.Fatalf("login for %q: got token present %t, error %v; want retry in %d seconds", id, login.Token != "", err, seconds)
	}
}

func TestLoginRetryScheduleAndExpiry(t *testing.T) {
	// Start between whole seconds so the first deadline keeps its fraction.
	now := time.Unix(1_800_000_000, 0).Add(250 * time.Millisecond)
	store := retryStore(t, filepath.Join(t.TempDir(), "accounts.sqlite"), &now)
	const id = "Player"
	createRetryUser(t, store, id)
	for range 4 {
		wantInvalidLogin(t, store, id)
	}
	for _, seconds := range []int{30, 60, 120, 240, 480, 900, 900} {
		wantLoginDelay(t, store, id, "incorrect password", seconds)
		deadline := now.Add(time.Duration(seconds) * time.Second)
		now = now.Add(600 * time.Millisecond)
		wantLoginDelay(t, store, id, retryPassword, seconds)
		now = deadline.Add(-200 * time.Millisecond)
		wantLoginDelay(t, store, id, retryPassword, 1)
		now = deadline
	}
}

func TestLoginRetryExpiresWhileWaitingForDatabaseConnection(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	store := retryStore(t, filepath.Join(t.TempDir(), "accounts.sqlite"), &now)
	const id = "player"
	createRetryUser(t, store, id)
	for range 4 {
		wantInvalidLogin(t, store, id)
	}
	wantLoginDelay(t, store, id, "incorrect password", 30)
	now = now.Add(29 * time.Second)
	synctest.Test(t, func(t *testing.T) {
		conn, err := store.db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		before := store.db.Stats().WaitCount
		result := make(chan error, 1)
		go func() {
			login, err := store.Login(t.Context(), id, retryPassword)
			if err == nil {
				_, err = store.Lookup(t.Context(), login.Token)
			}
			result <- err
		}()
		synctest.Wait()
		if store.db.Stats().WaitCount == before {
			t.Fatal("login did not queue for the held database connection")
		}
		now = now.Add(time.Second)
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		if err := <-result; err != nil {
			t.Fatalf("correct login after the queued read crossed the deadline: %v", err)
		}
	})
}

func TestLoginRetryReportsRemainingTimeAfterCommit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "accounts.sqlite")
	start := time.Unix(1_800_000_000, 0)
	store := retryStore(t, path, &start)
	observer := openStore(t, path)
	const id = "player"
	createRetryUser(t, store, id)
	for range 4 {
		wantInvalidLogin(t, store, id)
	}
	// SQLite changes data_version on this connection when another connection
	// commits. Advance the clock only once the fifth failure becomes visible.
	conn, err := observer.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	dataVersion := func() int {
		t.Helper()
		var version int
		if err := conn.QueryRowContext(t.Context(), "PRAGMA data_version").Scan(&version); err != nil {
			t.Fatal(err)
		}
		return version
	}
	before := dataVersion()
	store.now = func() time.Time {
		if dataVersion() != before {
			return start.Add(11*time.Second + 250*time.Millisecond)
		}
		return start
	}
	wantLoginDelay(t, store, id, "incorrect password", 19)
	wantLoginDelay(t, store, id, retryPassword, 19)
}

func TestLoginRetryRechecksBeforeIssuingVerifiedSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "accounts.sqlite")
	now := time.Unix(1_800_000_000, 0)
	first, second := retryStore(t, path, &now), retryStore(t, path, &now)
	const id = "player"
	createRetryUser(t, first, id)
	existing, err := first.Login(t.Context(), id, retryPassword)
	if err != nil {
		t.Fatal(err)
	}
	for range 4 {
		wantInvalidLogin(t, second, id)
	}
	wantLoginDelay(t, second, id, "incorrect password", 30)
	now = now.Add(27*time.Second + 500*time.Millisecond)
	denied, err := first.issue(t.Context(), existing.User, nil)
	var delay *RetryAfterError
	if denied.Token != "" || !errors.As(err, &delay) || delay.Seconds != 3 {
		t.Fatalf("session issuance after another store began a cooldown: %v", err)
	}
	if saved, err := first.Lookup(t.Context(), existing.Token); err != nil || saved.User != existing.User {
		t.Fatalf("existing session lost during cooldown: %v", err)
	}
	var sessions int
	if err := first.db.QueryRow("SELECT count(*) FROM login_sessions").Scan(&sessions); err != nil || sessions != 1 {
		t.Fatalf("session count during cooldown: %d, %v", sessions, err)
	}
}

func TestLoginRetryDuringRegistration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "accounts.sqlite")
	first, second := openStore(t, path), openStore(t, path)
	synctest.Test(t, func(t *testing.T) {
		const id = "new-player"
		// Hold the only verifier after Login reads the absent account. Register
		// the same credentials on the other connection before verification resumes.
		first.hashSlots = make(chan struct{}, 1)
		first.hashSlots <- struct{}{}
		type outcome struct {
			login Login
			err   error
		}
		result := make(chan outcome, 1)
		go func() {
			login, err := first.Login(t.Context(), id, retryPassword)
			result <- outcome{login, err}
		}()
		synctest.Wait()
		registered, err := second.Register(t.Context(), id, retryPassword)
		<-first.hashSlots
		if err != nil {
			t.Fatal(err)
		}
		got := <-result
		if got.err != nil || got.login.User != registered.User || got.login.Token == "" || got.login.Token == registered.Token {
			t.Fatalf("login with credentials registered during verification: %v", got.err)
		}
		if saved, err := second.Lookup(t.Context(), got.login.Token); err != nil || saved.User != registered.User {
			t.Fatalf("session issued to the newly registered account: %v", err)
		}
		var failures int
		if err := first.db.QueryRow("SELECT count(*) FROM login_attempts").Scan(&failures); err != nil || failures != 0 {
			t.Fatalf("attempts recorded for correct registered credentials: %d, %v", failures, err)
		}
	})
}

func TestLoginRetryInactivityUsesLastCountedFailure(t *testing.T) {
	now := time.Now()
	store := retryStore(t, filepath.Join(t.TempDir(), "accounts.sqlite"), &now)
	const id = "player"
	createRetryUser(t, store, id)
	for range 4 {
		wantInvalidLogin(t, store, id)
	}
	now = now.Add(30*time.Minute - time.Second)
	wantLoginDelay(t, store, id, "incorrect password", 30)
	now = now.Add(30 * time.Second)
	wantLoginDelay(t, store, id, "incorrect password", 60)
	lastFailure := now
	now = now.Add(59 * time.Second)
	wantLoginDelay(t, store, id, retryPassword, 1)
	now = lastFailure.Add(30 * time.Minute)
	for range 4 {
		wantInvalidLogin(t, store, id)
	}
	wantLoginDelay(t, store, id, "incorrect password", 30)
}

func TestLoginRetryRemovesExpiredAttemptsOnNextVerifiedLogin(t *testing.T) {
	for _, tc := range []struct {
		name     string
		password string
		wantErr  error
		wantRows int
	}{
		{"success", retryPassword, nil, 1},
		{"failure", "incorrect password", ErrInvalidLogin, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Unix(1_800_000_000, 0)
			store := retryStore(t, filepath.Join(t.TempDir(), "accounts.sqlite"), &now)
			for _, id := range []string{"expired-one", "expired-two", "recent", "current"} {
				createRetryUser(t, store, id)
			}
			wantInvalidLogin(t, store, "expired-one")
			wantInvalidLogin(t, store, "expired-two")
			now = now.Add(15 * time.Minute)
			for range 4 {
				wantInvalidLogin(t, store, "recent")
			}
			now = now.Add(15 * time.Minute)
			_, err := store.Login(t.Context(), "current", tc.password)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("verified login: got %v, want %v", err, tc.wantErr)
			}
			var rows int
			if err := store.db.QueryRow("SELECT count(*) FROM login_attempts").Scan(&rows); err != nil || rows != tc.wantRows {
				t.Fatalf("attempts left after cleanup: got %d, want %d, error %v", rows, tc.wantRows, err)
			}
			wantLoginDelay(t, store, "recent", "incorrect password", 30)
		})
	}
}

func TestLoginRetryAnswersBeforeWaitingForPasswordVerification(t *testing.T) {
	now := time.Now()
	store := retryStore(t, filepath.Join(t.TempDir(), "accounts.sqlite"), &now)
	const id = "player"
	createRetryUser(t, store, id)
	for range 4 {
		wantInvalidLogin(t, store, id)
	}
	wantLoginDelay(t, store, id, "incorrect password", 30)
	for range cap(store.hashSlots) {
		store.hashSlots <- struct{}{}
	}
	defer func() {
		for range cap(store.hashSlots) {
			<-store.hashSlots
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, err := store.Login(ctx, id, retryPassword)
	var delay *RetryAfterError
	if !errors.As(err, &delay) || delay.Seconds != 30 {
		t.Fatalf("blocked login with busy password verifiers: %v", err)
	}
}

func TestLoginRetryUnknownIDAndIndependentSpelling(t *testing.T) {
	now := time.Now()
	store := retryStore(t, filepath.Join(t.TempDir(), "accounts.sqlite"), &now)
	createRetryUser(t, store, "Player")
	for range 4 {
		wantInvalidLogin(t, store, "player")
	}
	wantLoginDelay(t, store, "player", "incorrect password", 30)
	if _, err := store.Login(t.Context(), "Player", retryPassword); err != nil {
		t.Fatalf("another spelling was blocked: %v", err)
	}
	wantLoginDelay(t, store, "player", "incorrect password", 30)
	wantInvalidLogin(t, store, "another-id")
	if _, err := store.Login(t.Context(), " ", retryPassword); !errors.Is(err, ErrIDRequired) {
		t.Fatalf("missing login ID: %v", err)
	}
	for range 5 {
		if _, err := store.Login(t.Context(), "Player", ""); !errors.Is(err, ErrPasswordRequired) {
			t.Fatalf("missing password: %v", err)
		}
	}
	wantInvalidLogin(t, store, "Player")
}

func TestLoginRetryResetCommitsWithSession(t *testing.T) {
	now := time.Now()
	store := retryStore(t, filepath.Join(t.TempDir(), "accounts.sqlite"), &now)
	const id = "player"
	createRetryUser(t, store, id)
	for range 4 {
		wantInvalidLogin(t, store, id)
	}
	if _, err := store.db.Exec("CREATE TRIGGER deny_session BEFORE INSERT ON login_sessions BEGIN SELECT RAISE(ABORT, 'refused by fixture'); END"); err != nil {
		t.Fatal(err)
	}
	if login, err := store.Login(t.Context(), id, retryPassword); err == nil || login.Token != "" {
		t.Fatal("failed session issuance returned a login")
	}
	if _, err := store.db.Exec("DROP TRIGGER deny_session"); err != nil {
		t.Fatal(err)
	}
	wantLoginDelay(t, store, id, "incorrect password", 30)
	if _, err := store.Register(t.Context(), id, retryPassword); !errors.Is(err, ErrIDTaken) {
		t.Fatalf("duplicate registration during cooldown: %v", err)
	}
	if _, err := store.Register(t.Context(), id, "x"); !errors.Is(err, ErrPasswordTooShort) {
		t.Fatalf("registration validation during cooldown: %v", err)
	}
	now = now.Add(30 * time.Second)
	login, err := store.Login(t.Context(), id, retryPassword)
	if err != nil || login.Token == "" {
		t.Fatalf("correct login after cooldown: %v", err)
	}
	if issued, err := store.Lookup(t.Context(), login.Token); err != nil || issued.User != login.User {
		t.Fatalf("issued session: %v", err)
	}
	for range 4 {
		wantInvalidLogin(t, store, id)
	}
	wantLoginDelay(t, store, id, "incorrect password", 30)
}

func TestLoginRetryAcrossConcurrentStoresAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "accounts.sqlite")
	now := time.Now()
	stores := []*Store{retryStore(t, path, &now), retryStore(t, path, &now)}
	const id = "player"
	createRetryUser(t, stores[0], id)
	const calls = 12
	start := make(chan struct{})
	results := make(chan error, calls)
	ctx := t.Context()
	for i := range calls {
		go func(store *Store) {
			<-start
			_, err := store.Login(ctx, id, "incorrect password")
			results <- err
		}(stores[i%len(stores)])
	}
	close(start)
	invalid, limited := 0, 0
	for range calls {
		err := <-results
		var delay *RetryAfterError
		switch {
		case errors.As(err, &delay) && delay.Seconds == 30:
			limited++
		case errors.Is(err, ErrInvalidLogin) && delay == nil:
			invalid++
		default:
			t.Errorf("concurrent login: %v", err)
		}
	}
	if invalid != 4 || limited != calls-4 {
		t.Fatalf("concurrent results: %d invalid, %d limited", invalid, limited)
	}
	for _, store := range stores {
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
	}
	store := retryStore(t, path, &now)
	wantLoginDelay(t, store, id, retryPassword, 30)
	now = now.Add(30 * time.Second)
	wantLoginDelay(t, store, id, "incorrect password", 60)
}
