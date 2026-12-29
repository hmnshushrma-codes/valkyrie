package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/hmnshushrma-codes/valkyrie/internal/appdir"
	"github.com/hmnshushrma-codes/valkyrie/internal/server"
)

// serveHooks lets tests and e2e builds change what serve does.
var serveHooks = struct {
	openBrowser func(url string) error
	configure   func(*server.Config)
	started     func(*server.Server)
	// stopOnStdinEOF makes serve stop when stdin closes. Only e2e builds
	// set it (Windows has no Ctrl-C to send to a child process); release
	// builds keep running, so `valkyrie serve < /dev/null &` works.
	stopOnStdinEOF bool
}{openBrowser: openBrowser}

func cmdServe(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	port := fs.Int("port", 0, "port on 127.0.0.1 (0 picks a free one)")
	noOpen := fs.Bool("no-open", false, "do not open the browser")
	tokenFile := fs.String("token-file", "", "also write the session token to this file (name must end in "+server.TokenFileSuffix+"); deleted on exit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if *port < 0 || *port > 65535 {
		return fmt.Errorf("--port must be between 0 and 65535")
	}
	home, err := appdir.Dir()
	if err != nil {
		return err
	}
	cfg := server.Config{Home: home, Port: *port, TokenFile: *tokenFile}
	if serveHooks.configure != nil {
		serveHooks.configure(&cfg)
	}
	srv, err := server.New(cfg)
	if err != nil {
		return err
	}
	for _, w := range srv.Warnings {
		fmt.Fprintln(stderr, "warning:", w)
	}

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	served := make(chan error, 1)
	go func() { served <- srv.Serve() }()

	fmt.Fprintf(stdout, "Valkyrie is running at %s (this computer only).\n", srv.URL())
	link := srv.NewLink()
	if *noOpen {
		fmt.Fprintf(stdout, "Open this link within 2 minutes; it works once:\n  %s\n", link)
	} else if err := serveHooks.openBrowser(link); err != nil {
		fmt.Fprintf(stdout, "Could not open a browser (%v). Open this link within 2 minutes; it works once:\n  %s\n", err, link)
	} else {
		fmt.Fprintln(stdout, "Opened your browser.")
	}
	if *tokenFile != "" {
		fmt.Fprintf(stdout, "Session token written to %s (removed when Valkyrie stops).\n", *tokenFile)
	}
	fmt.Fprintln(stdout, "Press Enter for a new link. Press Ctrl-C to stop.")
	if serveHooks.started != nil {
		serveHooks.started(srv)
	}

	// Each line on stdin prints a fresh link; it is never opened automatically.
	go func() {
		sc := bufio.NewScanner(stdin)
		for sc.Scan() {
			fmt.Fprintf(stdout, "New link (works once, for 2 minutes):\n  %s\n", srv.NewLink())
		}
		if serveHooks.stopOnStdinEOF {
			stop()
		}
	}()

	var serveErr error
	select {
	case <-ctx.Done():
		fmt.Fprintln(stdout, "Stopping…")
	case serveErr = <-served:
	}
	sctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil && !errors.Is(err, context.Canceled) {
		return errors.Join(serveErr, err)
	}
	return serveErr
}

func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}
