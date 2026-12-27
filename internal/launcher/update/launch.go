package update

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"
)

var errBusy = errors.New("server or update already running in this folder")

// HoldServer excludes updates while a desktop server is using this installation.
// Starting a server must still work on filesystems that cannot take a lock.
// Updating on such a filesystem fails closed.
func HoldServer() (*os.File, error) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		return nil, nil
	}
	path, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("locate server for update lock: %w", err)
	}
	f, err := lock(path, false)
	if err != nil {
		return nil, fmt.Errorf("lock running server: %w", err)
	}
	return f, nil
}

// Run is invoked only by the local update launcher. The target and the download
// source are fixed. Neither comes from a browser request or a command flag.
func Run(ctx context.Context, current string, out io.Writer) error {
	base, suffix, preview := strings.Cut(current, "-")
	if _, ok := parseVersion(base); !ok || preview && !strings.HasPrefix(suffix, "pre") && !strings.HasPrefix(suffix, "rc") {
		return errors.New("update requires a packaged desktop release")
	}
	server, err := openInstalled()
	if err != nil {
		return fmt.Errorf("cannot update (stop the server first): %w", err)
	}
	defer server.Close()
	client := &http.Client{Timeout: 2 * time.Minute, CheckRedirect: checkRedirect}
	if err := install(ctx, client, server, current, out); err != nil {
		return fmt.Errorf("update failed: %w", err)
	}
	return nil
}
