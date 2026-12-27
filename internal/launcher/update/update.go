package update

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

const (
	maxManifest = 64 << 10
	maxArchive  = 64 << 20
)

func checkRedirect(req *http.Request, via []*http.Request) error {
	u := req.URL
	if len(via) < 5 && u.Scheme == "https" && u.User == nil {
		switch u.Host {
		case "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
			return nil
		}
	}
	return errors.New("unexpected release download redirect")
}

func download(ctx context.Context, client *http.Client, address string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub returned HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return nil, errors.New("download too large")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if int64(len(data)) > limit {
		return nil, errors.New("download too large")
	}
	return data, err
}

func install(ctx context.Context, client *http.Client, held *os.File, current string, out io.Writer) error {
	server := held.Name()
	info, err := held.Stat()
	if err != nil {
		return err
	}
	entry, err := os.Lstat(server)
	if err != nil || !entry.Mode().IsRegular() || !os.SameFile(info, entry) {
		return errors.New("expected a regular server executable")
	}
	// A Unix launcher can start before another updater replaces the file
	// and acquire the lock afterwards. Windows already checked the private
	// copy against the locked file before entering install.
	if runtime.GOOS != "windows" {
		if err := checkVersion(ctx, server, current); err != nil {
			return fmt.Errorf("check installed server (run update again): %w", err)
		}
	}
	fmt.Fprintf(out, "Installed: %s (%s/%s). Checking GitHub for updates...\n", current, runtime.GOOS, runtime.GOARCH)
	manifest, err := download(ctx, client, releases+"latest/download/SHA256SUMS", maxManifest)
	if err != nil {
		return fmt.Errorf("check for updates: %w", err)
	}
	next, err := latest(string(manifest), runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return err
	}
	if !newer(current, next.version) {
		fmt.Fprintf(out, "No update needed. Latest stable release: %s.\n", next.version)
		return nil
	}
	fmt.Fprintf(out, "Downloading %s...\n", next.name)
	archive, err := download(ctx, client, releases+"download/v"+next.version+"/"+next.name, maxArchive)
	if err != nil {
		return fmt.Errorf("download %s: %w", next.name, err)
	}
	if sha256.Sum256(archive) != next.sum {
		return errors.New("release archive failed SHA-256 verification")
	}

	// Keep the existing file in place until a verified executable is ready on
	// the same filesystem. No other installed file participates in the rename.
	dir, err := os.MkdirTemp(filepath.Dir(server), ".wfeature-install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	candidate := filepath.Join(dir, filepath.Base(server))
	if err := stage(ctx, candidate, info.Mode().Perm(), next, archive); err != nil {
		return err
	}
	now, err := os.Lstat(server)
	if err != nil || !os.SameFile(info, now) {
		return errors.New("server changed during update, please retry")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		// Windows will not replace an executable while our write handle is open.
		if err := held.Close(); err != nil {
			return err
		}
	}
	if err := os.Rename(candidate, server); err != nil {
		return fmt.Errorf("replace server (stop it first): %w", err)
	}
	fmt.Fprintf(out, "Updated W-Feature to %s. Run the start launcher to play.\n", next.version)
	return nil
}

func stage(ctx context.Context, path string, mode os.FileMode, next release, archive []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	err = extract(archive, next.name, f)
	if err == nil && runtime.GOOS != "windows" {
		// Creation applies the updater's umask, which may exclude the
		// account that normally runs the server.
		err = f.Chmod(mode.Perm())
	}
	if err == nil {
		err = f.Sync()
	}
	closed := f.Close()
	if err != nil {
		return fmt.Errorf("unpack server: %w", err)
	}
	if closed != nil {
		return closed
	}
	if err := checkVersion(ctx, path, next.version); err != nil {
		return fmt.Errorf("check new server: %w", err)
	}
	return nil
}

func checkVersion(ctx context.Context, path, version string) error {
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probe, path, "-version")
	// A normal launch may override a handset setting with -number. The
	// version probe has no handset, including when probing older releases.
	cmd.Env = slices.DeleteFunc(cmd.Environ(), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return strings.EqualFold(key, "WFEATURE_PHONE_NUMBER")
	})
	got, err := cmd.Output()
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(got)) != "wfeature-server "+version+" (release)" {
		return fmt.Errorf("server did not report release %s", version)
	}
	return nil
}
