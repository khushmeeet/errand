// Command errand serves a todo app for one person.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // the browser names a zone, and a server may have no zone files
)

type config struct {
	addr, db string
	hosts    []string
}

func parse(args []string) (config, error) {
	flags := flag.NewFlagSet("errand", flag.ContinueOnError)
	addr := flags.String("addr", "127.0.0.1:8080", "address to listen on; there is no sign-in, so keep it private")
	db := flags.String("db", "errand.db", "database file, made on the first start")
	hosts := flags.String("hosts", "", "more names the browser may use for this server, comma-separated, such as its Tailscale name")
	if err := flags.Parse(args); err != nil {
		return config{}, err
	}
	if flags.NArg() > 0 {
		// Every flag after a stray word is skipped, and -db may be one of them.
		err := fmt.Errorf("don't know what to do with %q; a list of names takes commas and no spaces", flags.Arg(0))
		fmt.Fprintln(flags.Output(), err)
		return config{}, err
	}
	return config{*addr, *db, strings.Split(*hosts, ",")}, nil
}

func main() {
	c, err := parse(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return
	} else if err != nil {
		os.Exit(2)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, c, log); err != nil {
		log.Error("errand stopped", "error", err)
		os.Exit(1)
	}
}

// run serves until ctx ends, then gives open requests up to 5 seconds to finish.
func run(ctx context.Context, c config, log *slog.Logger) error {
	store, err := OpenStore(c.db, time.Now)
	if err != nil {
		return err
	}
	defer store.Close()

	ln, err := net.Listen("tcp", c.addr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           NewApp(store, time.Local, log, append(c.hosts, c.addr)...).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(ln) }()
	log.Info("errand is listening", "url", "http://"+ln.Addr().String(), "db", c.db)

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	wait, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(wait); errors.Is(err, context.DeadlineExceeded) {
		log.Warn("some requests did not finish in time")
		return srv.Close()
	} else {
		return err
	}
}
