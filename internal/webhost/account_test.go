package webhost

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/movingwoo/wfeature/internal/accounts"
	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/wsproto"
)

func sharedHost(t *testing.T) (*Server, string) {
	t.Helper()
	root, _ := checkpointServerFiles(t)
	writeCheckpointGame(t, root, "skt", checkpointSKTBrowserArchive(t, "java"))
	store, err := accounts.Open(filepath.Join(root, "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	opts := Options{Accounts: store, GameRoot: filepath.Join(root, "games"), AddedRoot: filepath.Join(root, "ext"),
		SaveRoot: filepath.Join(root, "saves", "custom-ktf"), LogRoot: filepath.Join(root, "logs")}
	if err := os.MkdirAll(opts.AddedRoot, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(opts.AddedRoot, "private.zip"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	server := newTestServer(t, opts)
	httpServer := httptest.NewServer(server)
	t.Cleanup(func() { server.CloseSessions(context.Background()); httpServer.Close() })
	return server, "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/api/session"
}

func accountRequest(server *Server, method, path string, body []byte, cookie *http.Cookie) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, "https://shared.example"+path, bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		request.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	server.ServeHTTP(response, request)
	return response
}

func accountCredentials(t *testing.T, s *Server, action, id, password string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]string{"id": id, "password": password})
	if err != nil {
		t.Fatal(err)
	}
	return accountRequest(s, http.MethodPost, "/api/"+action, body, nil)
}

func signIn(t *testing.T, s *Server, action, id string) *http.Cookie {
	t.Helper()
	answer := accountCredentials(t, s, action, id, "test password")
	if answer.Code/100 != 2 {
		t.Fatalf("%s %s: %d %s", action, id, answer.Code, answer.Body.String())
	}
	cookies := answer.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteLaxMode || cookies[0].Path != "/" {
		t.Fatalf("bad login cookie attributes")
	}
	return cookies[0]
}

func accountSocket(t *testing.T, addr string, cookie *http.Cookie) *wsproto.Conn {
	t.Helper()
	conn, _, err := wsproto.Dial(addr, http.Header{"Cookie": {cookie.Name + "=" + cookie.Value}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	expectMessage(t, conn, serverReady)
	return conn
}

func TestAccountFormWarnings(t *testing.T) {
	s, _ := sharedHost(t)
	signIn(t, s, "register", "player")
	const good = "test password"
	tests := []struct {
		action, id, password string
		status               int
		key                  string
	}{
		{"login", "", good, 400, "account.id-required"},
		{"login", "player", "", 400, "account.password-required"},
		{"register", "player", good, 409, "account.id-taken"},
		{"register", "   ", good, 400, "account.id-required"},
		{"register", "ab", good, 400, "account.id-too-short"},
		{"register", strings.Repeat("x", 21), good, 400, "account.id-too-long"},
		{"register", "user name", good, 400, "account.id-whitespace"},
		{"register", "user@name", good, 400, "account.id-characters"},
		{"register", "newbie", "", 400, "account.password-required"},
		{"register", "newbie", "1234567", 400, "account.password-too-short"},
		{"register", "newbie", strings.Repeat("x", 33), 400, "account.password-too-long"},
		{"register", "newbie", strings.Repeat(" ", 8), 400, "account.password-blank"},
	}
	limits := []string{"idMin", "3", "idMax", "20", "passwordMin", "8", "passwordMax", "32"}
	for _, tc := range tests {
		t.Run(tc.key, func(t *testing.T) {
			got := accountCredentials(t, s, tc.action, tc.id, tc.password)
			if got.Code != tc.status || got.Body.String() != pageSentence(t, tc.key, limits...) || got.Header().Get("Set-Cookie") != "" {
				t.Errorf("status %d, message %q, expected %d and %s", got.Code, got.Body.String(), tc.status, tc.key)
			}
		})
	}
	for _, body := range []string{"null", `{"password":false}`, `{"owner":"me"}`} {
		malformed := accountRequest(s, "POST", "/api/login", []byte(body), nil)
		if malformed.Code != 400 || malformed.Body.String() != pageSentence(t, "account.invalid-input") {
			t.Errorf("malformed request: %d %q", malformed.Code, malformed.Body.String())
		}
	}
	unauthorized := accountRequest(s, "GET", "/games.json", nil, nil)
	if unauthorized.Code != 401 || unauthorized.Body.String() != pageSentence(t, "account.login-required") {
		t.Errorf("login required: %d %q", unauthorized.Code, unauthorized.Body.String())
	}
	if body := get(t, s, "/").Body.String(); !strings.Contains(body, pageSentence(t, "account.signup-rules", limits...)) {
		t.Error("entry does not show the current registration limits")
	}
}

func TestLoginFailureResponsesAndCooldown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, err := accounts.Open(filepath.Join(t.TempDir(), "accounts.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		s := newTestServer(t, Options{Accounts: store})
		signIn(t, s, "register", "player")
		signIn(t, s, "register", "other")
		wantFailure := func(password string, status int, key, retry string) {
			t.Helper()
			known := accountCredentials(t, s, "login", "player", password)
			unknown := accountCredentials(t, s, "login", "unregistered", password)
			if known.Code != unknown.Code || known.Body.String() != unknown.Body.String() ||
				!reflect.DeepEqual(known.Header(), unknown.Header()) {
				t.Fatal("known and unknown login IDs received different failure responses")
			}
			if known.Header().Get("Set-Cookie") != "" || known.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("failed login set a cookie or allowed its response to be cached")
			}
			if got := known.Header().Get("Retry-After"); got != retry || known.Code != status ||
				known.Body.String() != pageSentence(t, key, "seconds", retry) {
				t.Fatalf("HTTP %d, Retry-After %q, body %q, expected %d, %q, %s", known.Code, got, known.Body.String(), status, retry, key)
			}
		}
		for range 4 {
			wantFailure("wrong password", http.StatusUnauthorized, "account.invalid-login-credentials", "")
		}
		wantFailure("wrong password", http.StatusTooManyRequests, "account.login-retry-after", "30")
		signIn(t, s, "login", "other")
		time.Sleep(30*time.Second - time.Millisecond)
		wantFailure("test password", http.StatusTooManyRequests, "account.login-retry-after", "1")
		time.Sleep(time.Millisecond)
		signIn(t, s, "login", "player")
	})
}

func TestAccountChangesUsePublicHTTPSOrigin(t *testing.T) {
	s, _ := sharedHost(t)
	for _, tc := range []struct {
		target, origin, peer, forwarded string
		want                            int
	}{
		{"https://shared.example", "https://SHARED.example:443", "192.0.2.1:1", "", 200},
		{"https://shared.example:8443", "https://shared.example:8443", "192.0.2.1:1", "", 200},
		{"https://[::1]:0443", "https://[::1]", "[::1]:1", "", 200},
		{"https://shared.example", "http://shared.example", "192.0.2.1:1", "", 403},
		{"https://shared.example:8443", "https://shared.example", "192.0.2.1:1", "", 403},
		{"http://shared.example:443", "https://shared.example", "127.0.0.1:1", "https", 200},
		{"http://shared.example", "https://shared.example", "192.0.2.1:1", "https", 403},
	} {
		for _, action := range []string{"login", "register", "logout"} {
			req := httptest.NewRequest(http.MethodPost, tc.target+"/api/"+action, nil)
			req.RemoteAddr = tc.peer
			req.Header.Set("Origin", tc.origin)
			if tc.forwarded != "" {
				req.Header.Set("X-Forwarded-Proto", tc.forwarded)
			}
			want := tc.want
			if want == 200 && action != "logout" {
				want = 400 // the origin passed and the empty credentials were checked
			}
			response := httptest.NewRecorder()
			s.ServeHTTP(response, req)
			if response.Code != want {
				t.Errorf("%s from %s to %s via %s: got %d, want %d", action, tc.origin, tc.target, tc.peer, response.Code, want)
			}
		}
	}
}

func TestAccountSocketObservesRevocationByAnotherStore(t *testing.T) {
	s, addr := sharedHost(t)
	player := signIn(t, s, "register", "player")
	login, err := s.accounts.Lookup(t.Context(), player.Value)
	if err != nil {
		t.Fatal(err)
	}
	other, err := accounts.Open(filepath.Join(filepath.Dir(s.gameRoot), "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	socket, idle := accountSocket(t, addr, player), accountSocket(t, addr, player)
	send(t, socket, clientMessage{Kind: clientStart, Game: sharedFixtureGame})
	started := expectMessage(t, socket, serverStarted).Started
	expectFrame(t, socket)
	archive, _, err := s.readGameArchive(sharedFixtureGame)
	if err != nil || !started.CanCheckpoint {
		t.Fatalf("quick-save fixture unavailable: %v", err)
	}
	second := newTestServer(t, Options{Accounts: other, SaveRoot: string(s.savePaths), GameRoot: s.gameRoot})
	if reply := accountRequest(second, http.MethodPost, "/api/logout", nil, player); reply.Code != http.StatusOK {
		t.Fatalf("logout on the other server: %d", reply.Code)
	}
	send(t, socket, clientMessage{Kind: clientQuickSave, ID: 2})
	expectSocketClosed(t, socket)
	expectSocketClosed(t, idle)
	waitForParked(t, s, 1)
	if checkpointExists(s.pathsFor(login.User).saveDirectory(started.Platform, started.SaveOwner), backend.SaveIdentity(archive)) {
		t.Fatal("a command issued after revocation wrote a quick save")
	}
}

func TestSharedPlayerRoutesAndLibrary(t *testing.T) {
	s, addr := sharedHost(t)
	for _, path := range []string{"/games.json", "/games/ktf/checkpoint.zip", "/api/savepack", "/api/checkpoint/preview", "/api/saves/owner", "/api/session", "/api/debug-log"} {
		if got := accountRequest(s, "GET", path, nil, nil); got.Code != 401 || got.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("anonymous %s: %d", path, got.Code)
		}
	}
	if conn, resp, err := wsproto.Dial(addr, nil); err == nil || resp == nil || resp.StatusCode != 401 {
		if conn != nil {
			conn.Close()
		}
		t.Fatal("anonymous upgrade was not refused")
	}
	if got := accountRequest(s, "GET", "/api/status", nil, nil); got.Code != 200 {
		t.Fatalf("status: %d", got.Code)
	}
	if got := accountRequest(s, "GET", "/api/account", nil, nil); got.Code != 200 || !strings.Contains(got.Body.String(), `"user":null`) {
		t.Fatalf("anonymous state: %d %s", got.Code, got.Body.String())
	}
	if got := accountRequest(s, "POST", "/api/register", []byte(`{"id":"one","password":"12345678","legacy":true}`), nil); got.Code != 400 {
		t.Fatalf("registration accepted extra fields: %d", got.Code)
	}
	a := signIn(t, s, "register", "first")
	list := accountRequest(s, "GET", "/games.json", nil, a)
	if list.Code != 200 || list.Header().Get("Cache-Control") != "no-store" || strings.Contains(list.Body.String(), "private") || !strings.Contains(list.Body.String(), "checkpoint") {
		t.Fatal("shared list or cache policy")
	}
	for _, action := range []struct{ method, path string }{{"GET", "/ext/private.zip"}, {"POST", "/api/games?name=other.zip"}, {"DELETE", "/api/games?game=ext/private.zip"}} {
		if got := accountRequest(s, action.method, action.path, []byte("bytes"), a); got.Code != 404 {
			t.Errorf("shared %s %s: %d", action.method, action.path, got.Code)
		}
	}
	if got := accountRequest(s, "GET", "/games/ktf/checkpoint.zip", nil, a); got.Code != 200 || got.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("authenticated archive read/cache policy")
	}
	cross := httptest.NewRequest("POST", "https://shared.example/api/logout", nil)
	cross.Header.Set("Origin", "https://other.example")
	cross.AddCookie(a)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, cross)
	if rec.Code != 403 {
		t.Errorf("cross-site logout: %d", rec.Code)
	}
}

func TestSharedSaveRootsAndLoginRevocation(t *testing.T) {
	s, addr := sharedHost(t)
	a, b := signIn(t, s, "register", "first"), signIn(t, s, "register", "second")
	other := signIn(t, s, "login", "first")
	for _, path := range []string{"/api/saves/owner", "/api/saves/ktf/owner", "/api/saves/skt/owner"} {
		if got := accountRequest(s, "PUT", path+"/state", []byte("a"), a); got.Code != 204 {
			t.Fatalf("put: %d", got.Code)
		}
		if got := accountRequest(s, "GET", path, nil, b); !strings.Contains(got.Body.String(), `"saves":{}`) {
			t.Fatal("another account's ordinary saves visible")
		}
	}
	first := accountSocket(t, addr, a)
	second := accountSocket(t, addr, b)
	const token = "11223344556677889900112233445566"
	send(t, first, clientMessage{Kind: clientStart, Game: "games/skt/checkpoint.zip", Token: token})
	expectMessage(t, first, serverStarted)
	expectFrame(t, first)
	send(t, second, clientMessage{Kind: clientResume, Token: token, Takeover: true})
	if reply := expectMessage(t, second, serverResumed); reply.Resumed || reply.Occupied {
		t.Fatalf("foreign token found an instance")
	}
	if got := accountRequest(s, "POST", "/api/logout", nil, a); got.Code/100 != 2 {
		t.Fatalf("logout: %d", got.Code)
	}
	waitForParked(t, s, 1)
	if got := accountRequest(s, "GET", "/games.json", nil, a); got.Code != 401 {
		t.Fatal("logout token still accepted")
	}
	returning := accountSocket(t, addr, other)
	send(t, returning, clientMessage{Kind: clientResume, Token: "99887766554433221100998877665544"})
	expectMessage(t, returning, serverStarted)
	expectFrame(t, returning)
}

func TestLoginExpiryClosesOnlyItsSockets(t *testing.T) {
	s, addr := sharedHost(t)
	first := signIn(t, s, "register", "player")
	second := signIn(t, s, "login", "player")
	// Give the first login a short lifetime before its sockets subscribe.
	db, err := sql.Open("sqlite", filepath.Join(filepath.Dir(s.gameRoot), "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	token := sha256.Sum256([]byte(first.Value))
	if _, err = db.Exec("UPDATE login_sessions SET expires_at=? WHERE token_digest=?", time.Now().Add(3*time.Second).Unix(), token[:]); err != nil {
		t.Fatal(err)
	}
	phone, idle := accountSocket(t, addr, first), accountSocket(t, addr, first)
	desktop := accountSocket(t, addr, second)
	send(t, phone, clientMessage{Kind: clientStart, Game: sharedFixtureGame})
	expectMessage(t, phone, serverStarted)
	expectFrame(t, phone)
	for _, socket := range []*wsproto.Conn{idle, phone} {
		expectSocketClosed(t, socket)
	}
	waitForParked(t, s, 1)
	if got := accountRequest(s, "GET", "/games.json", nil, first); got.Code != 401 {
		t.Fatalf("expired login: %d", got.Code)
	}
	send(t, desktop, clientMessage{Kind: clientResume})
	expectMessage(t, desktop, serverStarted)
	expectFrame(t, desktop)
}

func TestAccountTreesStayBesideACustomPersonalRoot(t *testing.T) {
	s := newTestServer(t, Options{SaveRoot: filepath.Join(t.TempDir(), "Users")})
	legacy := s.pathsFor(accounts.User{ID: "one", Legacy: true})
	other := s.pathsFor(accounts.User{ID: "two"})
	relative, err := filepath.Rel(string(legacy), string(other))
	if err != nil || filepath.IsLocal(relative) {
		t.Fatal("a bound account could traverse another account's saves")
	}
}

func TestSharedAccountSaveRootPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix directory permissions")
	}
	for _, tc := range []struct{ personal, private string }{{"ktf", "users"}, {"users", ".wfeature-users"}} {
		t.Run(tc.personal, func(t *testing.T) {
			base := t.TempDir()
			personal, private := filepath.Join(base, tc.personal), filepath.Join(base, tc.private)
			if err := os.Mkdir(personal, 0750); err != nil {
				t.Fatal(err)
			}
			mode := func(path string) os.FileMode {
				t.Helper()
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				return info.Mode().Perm()
			}
			personalMode, parentMode := mode(personal), mode(base)
			options := Options{SaveRoot: personal}
			newTestServer(t, options)
			if _, err := os.Stat(private); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("per-account directory after personal startup: %v", err)
			}
			options.Accounts = new(accounts.Store)
			newTestServer(t, options)
			if got := mode(private); got != 0700 {
				t.Fatalf("new per-account directory mode %04o, want 0700", got)
			}
			// Earlier shared servers created this directory with the process umask.
			if err := os.Chmod(private, 0755); err != nil {
				t.Fatal(err)
			}
			newTestServer(t, options)
			if got := mode(private); got != 0700 {
				t.Fatalf("existing per-account directory mode %04o, want 0700", got)
			}
			if mode(personal) != personalMode || mode(base) != parentMode {
				t.Fatal("shared startup changed the personal directory or its parent's permissions")
			}
		})
	}
}

func TestRelativeSharedSaveRootKeepsAllPlatformsInTheAccount(t *testing.T) {
	shell, err := filepath.Abs(filepath.Join("..", "..", "web"))
	if err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(t.TempDir(), "install", "work")
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)
	for _, base := range []string{".", "..", "custom-ktf"} {
		s := newTestServer(t, Options{Accounts: new(accounts.Store), SaveRoot: base, Client: os.DirFS(shell)})
		a := s.pathsFor(accounts.User{ID: "first"})
		b := s.pathsFor(accounts.User{ID: "second"})
		for platform := range platforms {
			if a.saveDirectory(platform, "owner") == b.saveDirectory(platform, "owner") {
				t.Fatalf("%q exposes %s saves", base, platform)
			}
		}
	}
}

func TestSharedListingAndOpenUseTheSameLibrary(t *testing.T) {
	s, _ := sharedHost(t)
	nested := filepath.Join(s.gameRoot, "group", "nested")
	if err := os.MkdirAll(nested, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "unlisted.zip"), []byte("outside picker"), 0600); err != nil {
		t.Fatal(err)
	}
	page := signIn(t, s, "register", "player")
	if res := accountRequest(s, "GET", "/games/group/nested/unlisted.zip", nil, page); res.Code != 403 {
		t.Fatalf("archive below a picker group: %d", res.Code)
	}
	if err := os.Symlink(filepath.Join(filepath.Dir(s.gameRoot), "ext"), filepath.Join(s.gameRoot, "linked")); err != nil {
		t.Skipf("cannot create a test symlink: %v", err)
	}
	got := accountRequest(s, "GET", "/games.json", nil, page)
	if got.Code != 200 || strings.Contains(got.Body.String(), "private") {
		t.Fatalf("unexpected library: %s", got.Body.String())
	}
	if res := accountRequest(s, "GET", "/games/linked/private.zip", nil, page); res.Code != 404 {
		t.Fatalf("outside archive: %d", res.Code)
	}
	for _, tc := range []struct {
		link, target, archive string
		listed                bool
	}{
		{"relative-group", "ktf", "relative-group/checkpoint.zip", true},
		{"relative.zip", filepath.Join("ktf", "checkpoint.zip"), "relative.zip", true},
		{"absolute-group", filepath.Join(s.gameRoot, "ktf"), "absolute-group/checkpoint.zip", false},
		{"absolute.zip", filepath.Join(s.gameRoot, "ktf", "checkpoint.zip"), "absolute.zip", false},
	} {
		if err := os.Symlink(tc.target, filepath.Join(s.gameRoot, tc.link)); err != nil {
			t.Fatal(err)
		}
		list := accountRequest(s, "GET", "/games.json", nil, page)
		download := accountRequest(s, "GET", "/games/"+tc.archive, nil, page)
		wantStatus := http.StatusNotFound
		if tc.listed {
			wantStatus = http.StatusOK
		}
		if strings.Contains(list.Body.String(), tc.archive) != tc.listed || download.Code != wantStatus {
			t.Errorf("archive link %s: listed %s, HTTP %d", tc.link, list.Body.String(), download.Code)
		}
	}
}

func TestIdleAccountSocketPicksUpLocalSaveBinding(t *testing.T) {
	s, addr := sharedHost(t)
	page := signIn(t, s, "register", "player")
	conn := accountSocket(t, addr, page)
	if err := s.accounts.BindLegacy(t.Context(), "player"); err != nil {
		t.Fatal(err)
	}
	send(t, conn, clientMessage{Kind: clientStart, Game: sharedFixtureGame, ID: 1})
	started := expectMessage(t, conn, serverStarted)
	path := "/api/saves/skt/" + url.PathEscape(started.Started.SaveOwner) + "/test"
	if got := accountRequest(s, "PUT", path, []byte("busy"), page); got.Code != 409 {
		t.Fatalf("HTTP and the existing socket chose different save roots: %d", got.Code)
	}
}
