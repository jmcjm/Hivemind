// Command fakecu serves the fake ClickUp API (internal/clickupfake) over the files in -dir for the
// shell test suite. Once it listens it writes its base URL, e.g. http://127.0.0.1:41234/api/v2, to
// <dir>/url; the suite waits for that file, exports HIVE_CLICKUP_API from it and stops the server
// with SIGTERM.
package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/jmcjm/Hivemind/internal/clickupfake"
)

func main() {
	dir := flag.String("dir", "", "the fake's directory (FAKE_CU)")
	flag.Parse()
	if *dir == "" {
		fmt.Fprintln(os.Stderr, "fakecu: -dir is required")
		os.Exit(2)
	}
	if err := run(*dir); err != nil {
		fmt.Fprintln(os.Stderr, "fakecu:", err)
		os.Exit(1)
	}
}

func run(dir string) error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: clickupfake.New(dir)}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()

	// The URL file appears whole or not at all, so the suite never reads half an address.
	url := "http://" + ln.Addr().String() + clickupfake.Prefix + "\n"
	tmp := filepath.Join(dir, ".url.tmp")
	if err := os.WriteFile(tmp, []byte(url), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, "url")); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	select {
	case <-ctx.Done():
		// Close, not Shutdown: a request held by the hang fault would keep Shutdown waiting.
		return srv.Close()
	case err := <-errc:
		return err
	}
}
