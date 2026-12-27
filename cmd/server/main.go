// Command server hosts the browser client over HTTP: the PWA shell, the game
// archives, the save API and the debug-log API, and the emulation sessions the
// page plays through. The sessions run in this process, which is why the server
// is Go: it is the emulator with a socket in front of it.
//
// A release is one binary per operating system. It carries the client inside
// itself, reads games from a directory beside it and is left running; the
// phone is a browser.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/movingwoo/wfeature/internal/accounts"
	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/launcher"
	"github.com/movingwoo/wfeature/internal/launcher/update"
	"github.com/movingwoo/wfeature/internal/webhost"
	"github.com/movingwoo/wfeature/internal/wipic"
	"github.com/movingwoo/wfeature/web"
)

// version names the release this binary came from. A release stamps it
// (`-ldflags "-X main.version=..."`, see the dist target); a build from a
// checkout stays "dev". A user who downloaded an archive has no other way to
// say which build they are running when something goes wrong.
var version = "dev"

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		// A command that already explained itself to the user in their own
		// words does not get a second, English line under it.
		if !errors.Is(err, errAlreadyReported) {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
}

// errAlreadyReported marks a failure the user has been told about. It still
// ends the process with a non-zero status, which is what a script around it
// reads.
var errAlreadyReported = errors.New("already reported")

// environmentOr lets the documented environment variables keep working while
// the flags take precedence, so a shell profile can set a game root once and a
// single run can still override it.
func environmentOr(name, fallback string) string {
	if value, ok := os.LookupEnv(name); ok && value != "" {
		return value
	}
	return fallback
}

// dataRoot decides where games, saves and logs live when nothing says
// otherwise. A checkout has var/ beside the working directory and keeps using
// it; a released binary is a single file the user dropped somewhere with a
// games/ folder next to it, and it would be surprising for that copy to read
// and write whichever directory it happened to be launched from.
//
// The rule is therefore: the working directory wins if it already looks like
// a checkout, and otherwise the executable's own directory does.
func dataRoot() (root string, layout string) {
	if info, err := os.Stat("var"); err == nil && info.IsDir() {
		return "var", "var/"
	}
	executable, err := os.Executable()
	if err != nil {
		return "var", "var/"
	}
	beside := filepath.Dir(executable)
	if info, err := os.Stat(filepath.Join(beside, "games")); err == nil && info.IsDir() {
		return beside, "beside the executable"
	}
	return "var", "var/"
}

// The two streams are the CLI's: `answer` carries what a user asked the
// command to print and `output` carries the run itself — the log, and what the
// flag package says about a mistyped flag. `-version` is an answer, so it has
// to be readable through a pipe; the log is not, so it stays out of one.
func run(arguments []string, answer, output *os.File) error {
	// Two of the four things a launcher does are questions about a server
	// rather than a server to run, and they are answered here so that the
	// double-click scripts beside a release are a line each instead of a
	// per-operating-system reimplementation. See internal/launcher.
	if len(arguments) > 0 {
		switch arguments[0] {
		case "status":
			return reportStatus(arguments[1:], answer, output)
		case "stop":
			return stopServer(arguments[1:], answer, output)
		}
	}

	flags := flag.NewFlagSet("server", flag.ContinueOnError)
	flags.SetOutput(output)
	root, layout := dataRoot()
	address := flags.String("addr", environmentOr("WFEATURE_ADDR", defaultAddress()),
		"address to listen on")
	webRoot := flags.String("web", environmentOr("WFEATURE_WEB_ROOT", "web"),
		"directory holding the client files; when it is missing the embedded copy is served")
	gameRoot := flags.String("games", environmentOr("WFEATURE_GAME_ROOT", webhost.GameRootIn(root)),
		"directory holding the game archives, grouped by platform")
	addedRoot := flags.String("ext", environmentOr("WFEATURE_ADDED_ROOT", webhost.AddedRootIn(root)),
		"directory holding the archives added from the page, which are the ones it may remove")
	saveRoot := flags.String("saves", environmentOr("WFEATURE_SAVE_ROOT", webhost.SaveRootIn(root)),
		"this profile's KTF save tree; other platforms are its siblings")
	logRoot := flags.String("logs", environmentOr("WFEATURE_LOG_ROOT", webhost.LogRootIn(root)),
		"directory receiving debug reports")
	number := flags.String("number", environmentOr("WFEATURE_PHONE_NUMBER", wipic.SubscriberNumber()),
		"the subscriber number this handset answers with; a shorter one opens a title that gates on billing")
	openPage := flags.Bool("open", environmentOr("WFEATURE_OPEN", "") != "",
		"open the page in a browser once the server is listening")
	secureAddress := flags.String("https", defaultHTTPS(),
		`the HTTPS listener: a port, host:port, or "off"; "auto" is 100 ports above -addr when that is reachable from the network`)
	certificateRoot := flags.String("tls", environmentOr("WFEATURE_TLS_ROOT", filepath.Join(root, "tls")),
		"directory keeping the HTTPS listener's self-signed certificate")
	multi := flags.Bool("multi", false, "serve the read-only library with player accounts and private saves")
	bindOwner := flags.String("bind-personal-saves", "", "with -multi, bind the personal save tree to this login ID and exit")
	showVersion := flags.Bool("version", false, "print the version and exit")
	// Older servers start serving on an unknown positional argument. A new
	// launcher must fail safely if copied next to one of those binaries.
	installUpdate := flags.Bool("update", false, "install the latest desktop release and exit (use the update launcher)")
	if err := flags.Parse(arguments); err != nil {
		return err
	}
	numberChosen := os.Getenv("WFEATURE_PHONE_NUMBER") != ""
	bindRequested, updateRequested := false, false
	flags.Visit(func(f *flag.Flag) {
		numberChosen = numberChosen || f.Name == "number"
		bindRequested = bindRequested || f.Name == "bind-personal-saves"
		updateRequested = updateRequested || f.Name == "update"
	})
	// The launcher supplies -update first. Even a second flag that sets
	// it to false must never turn that invocation into a server start.
	if updateRequested {
		if len(arguments) != 1 || !*installUpdate {
			return errors.New("-update takes no other arguments")
		}
		if backend.BuildProfile() != "release" {
			return errors.New("update requires a packaged desktop release")
		}
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		return update.Run(ctx, version, answer)
	}
	if numberChosen {
		if err := wipic.SetSubscriberNumber(*number); err != nil {
			return err
		}
	} else {
		wipic.ResetSubscriberNumber()
	}
	if *showVersion {
		fmt.Fprintf(answer, "wfeature-server %s (%s)\n", version, backend.BuildProfile())
		return nil
	}

	if bindRequested && (!*multi || *bindOwner == "") {
		return errors.New("-bind-personal-saves requires -multi and a login ID")
	}
	if version != "dev" {
		held, err := update.HoldServer()
		if err != nil {
			return err
		}
		if held != nil {
			defer held.Close()
		}
	}
	logger := backend.NewLogger(output)
	// The one move an upgrade makes: games added from the page before there
	// was an added root are in the game root, where the page cannot reach them
	// to remove them. See internal/webhost/adopt.go — it runs once.
	var store *accounts.Store
	if *multi {
		database, err := accountDatabasePath(root, *webRoot, *gameRoot, *addedRoot, *saveRoot, *certificateRoot)
		if err != nil {
			return err
		}
		store, err = accounts.Open(database)
		if err != nil {
			return fmt.Errorf("open shared account store: %w", err)
		}
		defer store.Close()
		if bindRequested {
			if err := store.BindLegacy(context.Background(), *bindOwner); err != nil {
				return err
			}
			fmt.Fprintln(answer, "Personal saves bound to the selected account.")
			return nil
		}
	} else {
		webhost.AdoptLooseGames(*gameRoot, *addedRoot, logger)
	}
	options := webhost.Options{
		Client:    web.Client(),
		Accounts:  store,
		GameRoot:  *gameRoot,
		AddedRoot: *addedRoot,
		SaveRoot:  *saveRoot,
		LogRoot:   *logRoot,
		Version:   version,
		Logger:    logger,
	}
	// A checkout serves its working copy so an edit to the page shows up on a
	// reload; a released binary has no such directory and serves what it
	// carries.
	source := "embedded"
	if info, err := os.Stat(*webRoot); err == nil && info.IsDir() {
		if *multi {
			files, err := os.OpenRoot(*webRoot)
			if err != nil {
				return err
			}
			defer files.Close()
			options.Client = files.FS()
		} else {
			options.Client = os.DirFS(*webRoot)
		}
		source = *webRoot
	}

	// The local stop request and a signal end at the same drain; this is the
	// channel the route closes. sync.Once keeps a second request from closing
	// a closed channel.
	shutdownRequested := make(chan struct{})
	var once sync.Once
	options.RequestShutdown = func() { once.Do(func() { close(shutdownRequested) }) }
	requestShutdown := shutdownRequested

	listener, err := listen(*address)
	if err != nil {
		return err
	}
	secure, err := listenSecurely(*secureAddress, *address, *certificateRoot, logger)
	if err != nil {
		listener.Close()
		return err
	}
	secureURL := ""
	if secure != nil {
		secureURL = "https://" + secure.Addr().String()
		options.SecurePort = secure.Addr().(*net.TCPAddr).Port
	}
	server, err := webhost.New(options)
	if err != nil {
		listener.Close()
		if secure != nil {
			secure.Close()
		}
		return err
	}
	// Which saves a session is playing should never be a guess, so the tree is
	// named on startup: the profiles keep separate ones.
	logger.Info("serving wfeature",
		"url", serverURL(listener),
		"https", secureURL,
		"version", version,
		"profile", server.Profile(),
		"client", source,
		"data", layout,
		"multi", *multi,
		"games", *gameRoot,
		"added", *addedRoot,
		"saves", *saveRoot)
	// The addresses above say where the server listens; a phone or another
	// computer needs the one it can reach it by.
	if port, ok := listener.Addr().(*net.TCPAddr); ok && !port.IP.IsLoopback() {
		report := launcher.Report{Port: port.Port, SecurePort: options.SecurePort}
		if other := report.LANURL(); other != "" {
			logger.Info("open from another device on the same network", "url", other, "https", report.SecureLANURL())
		}
	}

	if *openPage {
		openWhenServing(listener, secure, *multi, logger)
	}
	return serve(listener, secure, server, logger, requestShutdown)
}

// secureOffset is how far above the plain port "auto" puts the HTTPS one. The
// next port up is where a second server is usually moved to, so it is left
// alone.
const secureOffset = 100

// defaultHTTPS is -https when the flag is not given: WFEATURE_HTTPS_ADDR, then
// WFEATURE_HTTPS_PORT, as WFEATURE_ADDR and WFEATURE_PORT name the plain one.
func defaultHTTPS() string {
	return environmentOr("WFEATURE_HTTPS_ADDR", environmentOr("WFEATURE_HTTPS_PORT", "auto"))
}

// httpsAddress answers where the HTTPS listener goes: nowhere for "off" or
// nothing; a bare port on -addr's host, or every interface when -addr names
// none; a host:port as given; and for "auto" secureOffset ports above -addr
// when that is reachable from the network. A loopback address is a secure
// context already, and a socket is a proxy's to secure.
func httpsAddress(value, address string) (string, error) {
	switch value {
	case "", "off":
		return "", nil
	case "auto":
		return automaticHTTPSAddress(address), nil
	}
	if port, err := strconv.Atoi(value); err == nil {
		if port <= 0 || port > 65535 {
			return "", fmt.Errorf("-https: port %d is out of range", port)
		}
		host := ""
		if !strings.HasPrefix(address, unixPrefix) {
			host, _, _ = net.SplitHostPort(address)
		}
		return net.JoinHostPort(host, strconv.Itoa(port)), nil
	}
	if _, port, err := net.SplitHostPort(value); err != nil || port == "" {
		return "", fmt.Errorf("-https: expected a port, host:port, auto or off, got %q", value)
	}
	return value, nil
}

func automaticHTTPSAddress(address string) string {
	if strings.HasPrefix(address, unixPrefix) {
		return ""
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "localhost" {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return ""
	}
	number, err := strconv.Atoi(port)
	if err != nil || number <= 0 || number+secureOffset > 65535 {
		return ""
	}
	return net.JoinHostPort(host, strconv.Itoa(number+secureOffset))
}

// listenSecurely opens the HTTPS listener, presenting the certificate kept in
// dir. One that "auto" chose and cannot open is left out with a warning; the
// page still answers over plain HTTP. One given by address is required.
//
// **The port is opened before the certificate is looked at.** An address given
// to -https is one the kept certificate has to name, so an address this
// machine does not have — a typing slip, or a WFEATURE_HTTPS_ADDR from another
// network — used to make a new certificate, a new warning on every phone, for a
// listener that then could not open and a server that did not start.
func listenSecurely(value, address, dir string, logger *slog.Logger) (net.Listener, error) {
	secureAddress, err := httpsAddress(value, address)
	if err != nil || secureAddress == "" {
		return nil, err
	}
	required := value != "auto"
	fail := func(err error) (net.Listener, error) {
		if required {
			return nil, err
		}
		logger.Warn("serving without HTTPS", "error", err)
		return nil, nil
	}
	plain, err := listen(secureAddress)
	if err != nil {
		return fail(err)
	}
	certificate, created, err := secureCertificate(dir, reachableNames(), openedAddresses(secureAddress), reachableAddresses(), time.Now())
	if err != nil {
		_ = plain.Close()
		return fail(err)
	}
	if created {
		logger.Info("made a self-signed certificate for HTTPS; a browser warns once before it is accepted",
			"dir", dir, "names", certificate.Leaf.DNSNames, "addresses", certificate.Leaf.IPAddresses)
	}
	return secureListener(plain, certificate), nil
}

// openWhenServing shows the page once the port answers. A launcher used to
// sleep a second and hope; this waits for the listener to be answering as this
// server, which is the condition that was being guessed at.
func openWhenServing(listener, secure net.Listener, shared bool, logger *slog.Logger) {
	if shared {
		if secure == nil {
			logger.Info("open the proxy's HTTPS URL in a browser to sign in")
			return
		}
		// The HTTPS socket is already bound and the handler ready. The plain
		// listener may be on a different interface or a Unix socket.
		target := httpsBrowserURL(secure.Addr().(*net.TCPAddr))
		go func() {
			if err := launcher.OpenBrowser(target); err != nil {
				logger.Warn("open the shared server in a browser to sign in", "url", target, "error", err)
			}
		}()
		return
	}
	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		return
	}
	go func() {
		report, serving := launcher.WaitUntilServing(context.Background(), address.Port, 10*time.Second)
		if !serving {
			return
		}
		_ = launcher.OpenBrowser(report.URL())
	}()
}

func httpsBrowserURL(bound *net.TCPAddr) string {
	address := *bound
	if address.IP.IsUnspecified() {
		if address.IP.To4() != nil {
			address.IP = net.IPv4(127, 0, 0, 1)
		} else {
			address.IP = net.IPv6loopback
		}
		address.Zone = ""
	}
	return (&url.URL{Scheme: "https", Host: address.String()}).String()
}

// portArgument reads the port a launcher passes. The flag is the documented
// spelling and the bare number is what the scripts these commands replaced
// took, so `stop 11599` keeps working.
func portArgument(name string, arguments []string, output *os.File) (int, error) {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(output)
	port := flags.Int("port", defaultPort(), "the port the server is on")
	if err := flags.Parse(arguments); err != nil {
		return 0, err
	}
	switch rest := flags.Args(); len(rest) {
	case 0:
	case 1:
		value, err := strconv.Atoi(rest[0])
		if err != nil || value <= 0 || value > 65535 {
			return 0, fmt.Errorf("%s: expected a port number, got %q", name, rest[0])
		}
		*port = value
	default:
		return 0, fmt.Errorf("%s: expected at most one port, got %d arguments", name, len(rest))
	}
	return *port, nil
}

// defaultPort is the port every launcher, the page and the documentation use,
// unless the environment moved it.
func defaultPort() int {
	if value, err := strconv.Atoi(environmentOr("WFEATURE_PORT", "")); err == nil && value > 0 {
		return value
	}
	return launcher.DefaultPort
}

// These two commands print English, like everything else this binary writes.
// A release user does reach them — the launcher beside the server is a
// double-clicked script that runs one of them and shows the answer — but the
// launcher's own words are where that audience is addressed, in the language
// the packaging README uses. What the server says about itself is a port, a
// build and a pid, and it is read beside a log that has always been English.

// reportStatus says whether a server is up on a port and which build it is.
func reportStatus(arguments []string, answer, output *os.File) error {
	port, err := portArgument("status", arguments, output)
	if err != nil {
		return err
	}
	report := launcher.Query(context.Background(), port)
	switch report.State {
	case launcher.Ours:
		fmt.Fprintln(answer, "wfeature server is running.")
		fmt.Fprintf(answer, "  address    %s\n", report.URL())
		if lan := report.LANURL(); lan != "" {
			fmt.Fprintf(answer, "  other host %s\n", lan)
		}
		if secure := report.SecureLANURL(); secure != "" {
			fmt.Fprintf(answer, "  https      %s\n", secure)
		} else if secure := report.SecureURL(); secure != "" {
			fmt.Fprintf(answer, "  https      %s\n", secure)
		}
		fmt.Fprintf(answer, "  version    %s (%s)\n", versionOrUnknown(report.Version), report.Profile)
		fmt.Fprintf(answer, "  stop with  %s stop %d\n", launcherName(), port)
	case launcher.Foreign:
		fmt.Fprintf(answer, "Something is using port %d, but it is not a wfeature server.\n", port)
		fmt.Fprintf(answer, "  %s\n", foreignReason(report))
		if port < 65535 {
			fmt.Fprintf(answer, "  To start one on another port: %s -addr :%d\n", launcherName(), port+1)
		}
	default:
		fmt.Fprintf(answer, "No wfeature server on port %d.\n", port)
	}
	return nil
}

// foreignReason says what is known about whatever is holding the port, in the
// one line a person needs. The technical half stays in the report for a log.
func foreignReason(report launcher.Report) string {
	switch report.Reason {
	case launcher.OtherServer:
		return "Another program answers there."
	default:
		return "It accepts a connection but does not answer."
	}
}

func versionOrUnknown(version string) string {
	if version == "" {
		return "unknown"
	}
	return version
}

// stopServer stops the server on a port, and nothing else that happens to be
// there.
func stopServer(arguments []string, answer, output *os.File) error {
	port, err := portArgument("stop", arguments, output)
	if err != nil {
		return err
	}
	report, outcome, err := launcher.Stop(context.Background(), port)
	switch outcome {
	case launcher.AlreadyStopped:
		fmt.Fprintf(answer, "Nothing is on port %d; the server is already stopped.\n", port)
		return nil
	case launcher.Refused:
		if errors.Is(err, launcher.ErrNotOurs) {
			fmt.Fprintf(answer, "What is using port %d is not a wfeature server; leaving it alone.\n", port)
			fmt.Fprintf(answer, "  %s\n", foreignReason(report))
			return errAlreadyReported
		}
		return err
	case launcher.Signalled, launcher.Killed:
		fmt.Fprintf(answer, "Stopped the wfeature server (pid %d).\n", report.PID)
		fmt.Fprintln(answer, "  It did not answer a graceful stop, so it was forced.")
		return nil
	default:
		fmt.Fprintf(answer, "Stopped the wfeature server (pid %d).\n", report.PID)
		return nil
	}
}

// launcherName is how this binary was invoked, for the line that tells a user
// what to type next. A release user typed ./wfeature-server beside the games
// folder; a checkout typed a path into build/, and repeating the path they
// used is the half that can be pasted back.
func launcherName() string {
	if invoked := os.Args[0]; strings.ContainsRune(invoked, filepath.Separator) {
		return invoked
	}
	executable, err := os.Executable()
	if err != nil {
		return "wfeature-server"
	}
	return "." + string(filepath.Separator) + filepath.Base(executable)
}

// defaultAddress keeps the port the page and the documentation already use,
// and binds every interface so a phone on the same network can reach it —
// which is the entire point of running a server rather than a desktop app.
func defaultAddress() string {
	host := environmentOr("WFEATURE_HOST", "")
	port := environmentOr("WFEATURE_PORT", "11541")
	return net.JoinHostPort(host, port)
}

// unixPrefix marks an -addr that names a Unix domain socket rather than a
// host and port.
const unixPrefix = "unix:"

// socketMode is what a fresh socket file is left at. A reverse proxy runs as
// its own user, so it reaches the socket through the group: run the server
// with that group — systemd's `Group=` — and the pair works without the socket
// being writable by everyone on the machine. See running.md.
const socketMode = 0o660

// listen opens what -addr names: a TCP port, or a Unix domain socket when the
// address begins with `unix:`.
//
// The socket exists for one arrangement — a reverse proxy in front, terminating
// TLS and forwarding to a path instead of a port. Nothing above this line knows
// which it got: the rest of the server is written against net.Listener, and the
// session, the save API and the WebSocket upgrade are the same either way.
func listen(address string) (net.Listener, error) {
	path, ok := strings.CutPrefix(address, unixPrefix)
	if !ok {
		listener, err := net.Listen("tcp", address)
		if err != nil {
			return nil, fmt.Errorf("listen on %s: %w", address, err)
		}
		return listener, nil
	}
	if path == "" {
		return nil, fmt.Errorf("listen on %s: no socket path after %q", address, unixPrefix)
	}
	if err := clearStaleSocket(path); err != nil {
		return nil, err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", path, err)
	}
	// The mode is set after the bind rather than through the umask, because the
	// umask belongs to whoever started the process and this has to be the same
	// either way. Go removes the file again when the listener closes.
	if err := os.Chmod(path, socketMode); err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("set the mode of %s: %w", path, err)
	}
	return listener, nil
}

// clearStaleSocket removes a socket file left behind by a server that did not
// get to close it — a kill, a power cut — because binding onto one fails with
// "address already in use" and reads exactly like a port conflict.
//
// **What it must not do is remove a socket a live server is serving.** So the
// file is not deleted for existing: it is connected to first, and only a
// refused connection says nobody is behind it. A path that is not a socket at
// all is left alone too, since that is a mistake in the argument rather than
// this server's leftover.
func clearStaleSocket(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("listen on %s: the path exists and is not a socket", path)
	}
	connection, err := net.DialTimeout("unix", path, time.Second)
	if err == nil {
		_ = connection.Close()
		return fmt.Errorf("listen on %s: a server is already serving this socket", path)
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove the stale socket %s: %w", path, err)
	}
	return nil
}

// serverURL is what the startup line prints. A socket has no host to put in a
// URL, so it prints the path it is answering on instead — the address a proxy
// is pointed at.
func serverURL(listener net.Listener) string {
	if listener.Addr().Network() == "unix" {
		return unixPrefix + listener.Addr().String()
	}
	return "http://" + listener.Addr().String()
}

func serve(listener, secure net.Listener, handler *webhost.Server, logger *slog.Logger, requested <-chan struct{}) error {
	httpServer := &http.Server{
		Handler: handler,
		// A game archive is tens of megabytes over a home network, so the
		// read and write timeouts both have to leave a slow phone time to
		// finish carrying one. They are the bound on a request that stops
		// making progress rather than a rate anyone is held to: a phone that
		// walks out of range mid-upload used to hold its connection and its
		// goroutine until the operating system gave up, and there was no
		// bound at all on the read half.
		//
		// **ReadTimeout does not reach the session socket**, which is the
		// reason this was left off for as long as it was. `net/http` clears
		// both connection deadlines when a handler hijacks — see
		// `hijackLocked` — so a websocket keeps none of this, and a session
		// idling many times past the timeout still reads and writes both
		// ways. `TestTheSessionSocketOutlivesTheServersReadTimeout` in
		// `internal/webhost` is that fact, kept as a test rather than as a
		// belief.
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       10 * time.Minute,
		WriteTimeout:      10 * time.Minute,
	}
	servers := []*http.Server{httpServer}
	listeners := []net.Listener{listener}
	if secure != nil {
		// The HTTPS listener serves the same handler under the same bounds.
		secureServer := &http.Server{Handler: handler, ReadHeaderTimeout: httpServer.ReadHeaderTimeout,
			ReadTimeout: httpServer.ReadTimeout, WriteTimeout: httpServer.WriteTimeout,
			ErrorLog: slog.NewLogLogger(logger.Handler(), slog.LevelDebug)}
		servers = append(servers, secureServer)
		listeners = append(listeners, secure)
	}

	// Ctrl-C during a save write should still finish the write, so the server
	// stops accepting and drains rather than dropping its connections.
	//
	// Closing the window the server runs in is the other way a player stops
	// it, and the release archives' READMEs say so. On macOS and Linux that
	// hangs up its terminal, and an unhandled SIGHUP ended the process on the
	// spot: no drain, so a game whose tab had been closed — parked, with no
	// time limit, until the server stops — was never closed, and what its
	// title had not yet handed to the save store went with the process.
	// Windows delivers a closing console as SIGTERM, and ends the process a
	// few seconds later whatever this does (see docs/running.md).
	//
	// A hangup the server was started ignoring stays ignored. That is `nohup`,
	// or a shell's `trap '' HUP`, and it is how a server on a headless machine
	// is kept up past the session that started it: asked for, the signal is
	// no longer ignored, and logging out stopped the server it was meant to
	// outlive.
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) {
		signals = append(signals, syscall.SIGHUP)
	}
	signalled, stop := signal.NotifyContext(context.Background(), signals...)
	defer stop()
	// A log nobody reads any more must not end the drain. The Android app
	// stops the server with Process.destroy(), which sends SIGTERM and then
	// closes the pipe the server logs to, and a Go program that writes to a
	// broken standard error is ended by SIGPIPE: "shutting down" was enough
	// to lose the games' last saves. Ignored, the write fails with EPIPE and
	// the drain goes on.
	signal.Ignore(syscall.SIGPIPE)

	failed := make(chan error, len(servers))
	for index, server := range servers {
		go func() { failed <- server.Serve(listeners[index]) }()
	}

	select {
	case err := <-failed:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		// One listener failing ends the server; the other stops with it.
		for _, server := range servers {
			server.Close()
		}
		return err
	case <-requested:
		logger.Info("shutting down")
		return drain(servers, handler, logger)
	case <-signalled.Done():
		logger.Info("shutting down")
		return drain(servers, handler, logger)
	}
}

// drain stops accepting and finishes what is in flight, which is what makes a
// stop safe during a save write. Every way of asking ends here: the signals a
// window's Ctrl-C, a terminate and a closed window send, and the local request
// POST /api/shutdown makes.
func drain(servers []*http.Server, handler *webhost.Server, logger *slog.Logger) error {
	shutdown, cancel := context.WithTimeout(context.Background(), webhost.StopDeadline)
	defer cancel()
	// Shutdown neither closes nor waits for a hijacked connection, and a
	// session socket is one. A game whose page is still attached therefore has
	// to be closed by the handler, or it ends with the process and takes with
	// it whatever its title had written and not yet handed to the save store.
	// A game waiting for a page to come back is closed by the same call: it
	// has no window left to wait in.
	//
	// The two run side by side so that each has the whole deadline. Taken in
	// turn, a request that stalled — an archive a phone stopped uploading —
	// would spend the time the games needed to close.
	games := make(chan struct{})
	go func() {
		defer close(games)
		handler.CloseSessions(shutdown)
	}()
	var stopped sync.WaitGroup
	for _, server := range servers {
		stopped.Go(func() {
			if err := server.Shutdown(shutdown); err != nil {
				logger.Error("shutdown was not clean", "error", err)
			}
		})
	}
	stopped.Wait()
	<-games
	return nil
}
