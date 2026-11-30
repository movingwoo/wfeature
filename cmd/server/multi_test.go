package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/movingwoo/wfeature/internal/accounts"
)

func TestMultiSelectsStorageBeforeLooseArchiveAdoption(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	library := filepath.Join("var", "games")
	if err := os.MkdirAll(library, 0700); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(library, "loose.zip")
	if err := os.WriteFile(archive, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join("var", "accounts.sqlite")
	if err := os.WriteFile(store, []byte("invalid database"), 0600); err != nil {
		t.Fatal(err)
	}
	stream, err := os.CreateTemp(t.TempDir(), "output")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if err := run([]string{"-multi", "-games", library}, stream, stream); err == nil || !strings.Contains(err.Error(), "account store") {
		t.Fatalf("startup with damaged shared store: %v", err)
	}
	if _, err := os.Stat(archive); err != nil {
		t.Fatal("shared startup adopted a loose archive", err)
	}
	// An unusable listener stops this personal launch after adoption.
	if err := run([]string{"-games", library, "-ext", filepath.Join("var", "ext"), "-addr", "invalid address"}, stream, stream); err == nil || strings.Contains(err.Error(), "account store") {
		t.Fatalf("personal launch: %v", err)
	}
	if body, err := os.ReadFile(filepath.Join("var", "ext", "loose.zip")); err != nil || string(body) != "fixture" {
		t.Fatal("personal launch did not adopt the archive", err)
	}
	if body, err := os.ReadFile(store); err != nil || string(body) != "invalid database" {
		t.Fatal("personal launch touched the account database", err)
	}
}

func TestSharedAccountFileMustBeOutsideServedRoots(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("var", 0700); err != nil {
		t.Fatal(err)
	}
	unsafeRoots := [][]string{
		{"-web", "."},
		{"-games", "var"},
		{"-saves", "."},
		{"-web", "public", "-games", "public/library"},
		{"-web", "data/users/player", "-saves", "data/custom"},
	}
	if _, err := os.Stat("VAR"); err == nil {
		unsafeRoots = append(unsafeRoots, []string{"-web", "VAR"})
	}
	for _, flags := range unsafeRoots {
		err := run(append([]string{"-multi", "-addr", "invalid"}, flags...), os.Stdout, os.Stderr)
		if err == nil || !strings.Contains(err.Error(), "overlaps") {
			t.Fatalf("overlapping root %v: %v", flags, err)
		}
		if _, err := os.Stat("var/accounts.sqlite"); !os.IsNotExist(err) {
			t.Fatal("created a database inside a served directory")
		}
	}
}

func TestSharedTLSKeyMustBeOutsideWebAndSaveRoots(t *testing.T) {
	for _, tc := range []struct{ name, saves, tls string }{
		{"web", "saves/custom", "web/tls"},
		{"custom personal saves", "saves/custom", "saves/custom/owner"},
		{"sibling platform", "saves/custom", "saves/lgt/owner"},
		{"account saves", "saves/custom", "saves/users/player/ktf/owner"},
		{"alternate account saves", "saves/users", "saves/.wfeature-users/player"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			flags := []string{"-multi", "-addr", "invalid", "-https", "off", "-web", "web", "-saves", tc.saves, "-tls", tc.tls}
			err := run(flags, os.Stdout, os.Stderr)
			if err == nil || !strings.Contains(err.Error(), "TLS private key") {
				t.Fatalf("shared startup with -tls %q: %v", tc.tls, err)
			}
			if _, err := os.Stat("var/accounts.sqlite"); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("account database after rejected startup: %v", err)
			}
		})
	}
}

func TestSharedTLSKeyChecksBothLinkTargetAndRenewalLocation(t *testing.T) {
	for _, tc := range []struct{ tls, target string }{{"private", "web"}, {"web", "private"}} {
		t.Run(tc.tls, func(t *testing.T) {
			t.Chdir(t.TempDir())
			for _, dir := range []string{"web", "private"} {
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(tc.target, "fixture"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join("..", tc.target, "fixture"), filepath.Join(tc.tls, keyFile)); err != nil {
				t.Skipf("file symlinks unavailable: %v", err)
			}
			err := run([]string{"-multi", "-addr", "invalid", "-web", "web", "-tls", tc.tls}, os.Stdout, os.Stderr)
			if err == nil || !strings.Contains(err.Error(), "TLS private key") {
				t.Fatalf("shared startup with linked key in %q: %v", tc.tls, err)
			}
		})
	}
}

func TestSharedTLSKeyMayBeBesideServedDirectories(t *testing.T) {
	t.Chdir(t.TempDir())
	err := run([]string{"-multi", "-tls", ".", "-web", "web", "-saves", "saves/ktf", "-bind-personal-saves", "missing"}, os.Stdout, os.Stderr)
	if !errors.Is(err, accounts.ErrIDNotFound) {
		t.Fatalf("shared startup with a separate key did not reach account setup: %v", err)
	}
}

func TestSharedAccountDatabaseUnixPathLimit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows uses a different SQLite VFS")
	}
	for _, length := range []int{504, 505} {
		t.Run(strconv.Itoa(length), func(t *testing.T) {
			base, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			// Include a multibyte character and split the padding between two
			// directories so neither component reaches its filesystem limit.
			padding := length - len(filepath.Join(base, "\u754c", "b", "accounts.sqlite"))
			if padding < 0 {
				t.Skip("temporary directory is longer than the boundary fixture")
			}
			root := filepath.Join(base, "\u754c"+strings.Repeat("a", padding/2), "b"+strings.Repeat("b", padding-padding/2))
			if err := os.MkdirAll(root, 0700); err != nil {
				t.Fatal(err)
			}
			t.Chdir(t.TempDir())
			if err := os.Symlink(root, "var"); err != nil {
				t.Fatal(err)
			}
			err = run([]string{"-multi", "-bind-personal-saves", "missing"}, os.Stdout, os.Stderr)
			if length == 504 {
				if !errors.Is(err, accounts.ErrIDNotFound) {
					t.Fatalf("shared startup did not reach the account lookup: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "shorten the installation path") || !strings.Contains(err.Error(), "504") {
				t.Errorf("missing path limit and operator action: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(root, "accounts.sqlite")); !os.IsNotExist(err) {
				t.Errorf("shared startup created an account file at %d bytes: %v", length, err)
			}
		})
	}
}

func TestSharedStorageLocations(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, tt := range []struct {
		name, root, web, games, added, saves string
		ok                                   bool
	}{
		{"separate siblings", ".", "web", "games", "ext", "custom", true},
		{"empty public roots", ".", "", "", "", "saves/ktf", true},
		{"similar names", ".", "web", "web-games", "web-added", "web-saves/custom", true},
		{"public contains library", ".", "web", "web/library", "ext", "saves/ktf", false},
		{"library contains public", ".", "library/group", "library", "ext", "saves/ktf", false},
		{"public contains added archives", ".", "web", "games", "web/added", "saves/ktf", false},
		{"public contains custom saves", ".", "web", "games", "ext", "web/saves/custom", false},
		{"public inside legacy explicit ktf", ".", "saves/ktf/owner", "games", "ext", "saves/custom", false},
		{"public inside lgt", ".", "saves/lgt/owner", "games", "ext", "saves/custom", false},
		{"public inside private saves", ".", "saves/users/player", "games", "ext", "saves/custom", false},
		{"public inside alternate private saves", ".", "saves/.wfeature-users/player", "games", "ext", "saves/users", false},
		{"library under skt saves", ".", "web", "saves/skt/owner", "ext", "saves/custom", false},
		{"database in custom personal saves", "saves/custom/owner", "web", "games", "ext", "saves/custom", false},
		{"database in skt personal saves", "saves/skt/owner", "web", "games", "ext", "saves/custom", false},
		{"database in account saves", "saves/users/player/lgt/owner", "web", "games", "ext", "saves/custom", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := accountDatabasePath(tt.root, tt.web, tt.games, tt.added, tt.saves, "tls")
			if (err == nil) != tt.ok {
				t.Fatalf("expected valid=%v, got %v", tt.ok, err)
			}
		})
	}
}

func TestSharedStorageResolvesDirectoryAliases(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, directory := range []string{"web", "saves"} {
		if err := os.Mkdir(directory, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../web", "saves/lgt"); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	if _, err := accountDatabasePath(".", "web", "games", "ext", "saves/custom", "tls"); err == nil {
		t.Fatal("accepted a personal platform tree pointing to the public directory")
	}
}

func TestSharedPersonalAndAccountSaveRootsMustBeSeparate(t *testing.T) {
	for _, tc := range []struct{ link, target string }{
		{"custom", "users"},
		{"skt", "users/player"},
		{"users", "lgt/private"},
	} {
		t.Run(tc.link, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.MkdirAll(filepath.Join("saves", tc.target), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(tc.target, filepath.Join("saves", tc.link)); err != nil {
				t.Skipf("directory symlinks unavailable: %v", err)
			}
			if _, err := accountDatabasePath(".", "web", "games", "ext", "saves/custom", "tls"); err == nil {
				t.Fatal("accepted a personal save root overlapping per-account storage")
			}
		})
	}
}

func TestSharedStorageChecksUncreatedPathAliases(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, tt := range []struct{ root, web string }{
		{"var", "VAR"},
		{"future/data", "Future/DATA"},
		{"future/Straße", "FUTURE/STRASSE"},
		{"future/cafe\u0301", "future/CAFÉ"},
	} {
		if _, err := accountDatabasePath(tt.root, tt.web, "games", "ext", "saves/custom", "tls"); err == nil {
			t.Errorf("accepted ambiguous new directories %q and %q", tt.root, tt.web)
		}
	}
	if _, err := accountDatabasePath("future/private", "FUTURE/public", "games", "ext", "saves/custom", "tls"); err != nil {
		t.Fatal("refused disjoint new directories", err)
	}
	if children, err := os.ReadDir("."); err != nil || len(children) != 0 {
		t.Fatalf("path check changed the empty installation: %v, %v", children, err)
	}
}

func TestSharedStorageUsesExistingDirectoryIdentity(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("data", 0700); err != nil {
		t.Fatal(err)
	}
	err := os.Mkdir("DATA", 0700)
	alias := os.IsExist(err)
	if err != nil && !alias {
		t.Fatal(err)
	}
	_, err = accountDatabasePath("data/future", "DATA/FUTURE", "games", "ext", "saves/custom", "tls")
	if (err != nil) != alias {
		t.Fatalf("existing directories alias=%v, path check returned %v", alias, err)
	}
}

func TestSharedStorageResolvesLinksBeforeParentComponents(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("real/child", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real/child", "jump"); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	if _, err := accountDatabasePath(".", "real/web", "jump/../web/games", "ext", "saves/custom", "tls"); err == nil {
		t.Fatal("accepted a library inside the public tree through a parent alias")
	}
}

func TestSharedStorageResolvesWorkingDirectoryAlias(t *testing.T) {
	dir := t.TempDir()
	alias := filepath.Join(t.TempDir(), "work")
	if err := os.Symlink(dir, alias); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	t.Chdir(alias)
	if _, err := accountDatabasePath(".", "web", filepath.Join(dir, "web", "games"), "ext", "saves/custom", "tls"); err == nil {
		t.Fatal("accepted overlapping absolute and relative paths below the working directory")
	}
}

func TestSharedStorageRejectsDanglingLinks(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Symlink("absent", "link"); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for _, path := range []string{"link", "link/accounts.sqlite"} {
		if _, err := resolvedLocation(path); err == nil {
			t.Errorf("accepted a dangling link in %q", path)
		}
	}
	if _, err := resolvedLocation("absent/accounts.sqlite"); err != nil {
		t.Fatalf("new database location: %v", err)
	}
}

func TestPersonalBindingRequiresALoginID(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, args := range [][]string{{"-multi", "-bind-personal-saves="}, {"-bind-personal-saves", "player"}} {
		err := run(append(args, "-addr", "invalid"), os.Stdout, os.Stderr)
		if err == nil || !strings.Contains(err.Error(), "-bind-personal-saves requires") {
			t.Fatalf("invalid binding %v: %v", args, err)
		}
		if _, err := os.Stat("var/accounts.sqlite"); !os.IsNotExist(err) {
			t.Fatal("invalid setup created the account store")
		}
	}
}
