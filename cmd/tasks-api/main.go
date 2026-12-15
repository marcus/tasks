// Command tasks-api serves one task store over loopback HTTP or private pipes.
//
// Network mode is loopback only. The flag refuses other bind addresses,
// the listener binds 127.0.0.1, and the server accepts only the configured
// port on 127.0.0.1 or localhost in the Host header.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/marcus/tasks/internal/api"
	"github.com/marcus/tasks/internal/application"
	"github.com/marcus/tasks/internal/buildinfo"
	"github.com/marcus/tasks/internal/config"
	"github.com/marcus/tasks/internal/determinism"
	"github.com/marcus/tasks/internal/journal"
	"github.com/marcus/tasks/internal/store"
	"github.com/marcus/tasks/internal/taskquery"
	"github.com/marcus/tasks/internal/temporal"
	"github.com/marcus/tasks/internal/updatestamp"
)

func main() { os.Exit(run(os.Args[1:])) }

func run(argv []string) int {
	flags := flag.NewFlagSet("tasks-api", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	bind := flags.String("bind", "127.0.0.1", "Bind address (127.0.0.1 only)")
	port := flags.Int("port", 4747, "Loopback port (default 4747)")
	pathsJSON := flags.Bool("paths-json", false, "Print resolved library locations without opening the store, then exit")
	stdio := flags.Bool("stdio", false, "Serve JSON lines on stdin/stdout without opening a socket")
	version := flags.Bool("version", false, "Print version and exit")
	flags.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: tasks-api [--port PORT] [--stdio | --paths-json]")
		flags.PrintDefaults()
	}
	if err := flags.Parse(argv); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "tasks-api does not accept positional arguments")
		return 1
	}
	if *version {
		fmt.Println(buildinfo.String("tasks-api"))
		return 0
	}
	if *bind != "127.0.0.1" {
		fmt.Fprintln(os.Stderr, "tasks-api supports only the 127.0.0.1 loopback bind")
		return 1
	}
	if *port < 1 || *port > 65535 {
		fmt.Fprintln(os.Stderr, "tasks-api port must be between 1 and 65535")
		return 1
	}

	env := determinism.OSEnv()
	paths := config.Resolve("", env, nil)
	if *pathsJSON {
		if *stdio {
			fmt.Fprintln(os.Stderr, "choose either --stdio or --paths-json")
			return 1
		}
		if err := printPaths(os.Stdout, paths); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
	if !paths.Configured {
		fmt.Fprintln(os.Stderr, config.ConfigurationRequiredMessage(paths))
		return 1
	}
	for _, warning := range paths.Warnings {
		fmt.Fprintln(os.Stderr, warning)
	}

	var log io.Writer = os.Stderr
	if *stdio {
		// A host may read stderr only on startup failure. Per-request logs
		// would eventually fill that pipe and stall the next response.
		log = nil
	}
	server, err := buildServer(paths, env, *port, log)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tasks-api: "+err.Error())
		return 1
	}

	host := fmt.Sprintf("127.0.0.1:%d", *port)
	if *stdio {
		if err := serveStdio(os.Stdin, os.Stdout, host, server); err != nil {
			fmt.Fprintln(os.Stderr, "tasks-api: "+err.Error())
			return 1
		}
		return 0
	}

	listener, err := net.Listen("tcp", host)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tasks-api: "+err.Error())
		return 1
	}
	fmt.Printf("tasks-api listening on http://127.0.0.1:%d\n", *port)
	fmt.Printf("tasks source: %s; archive source: %s\n",
		paths.Sources["org"], paths.Sources["archive"])

	return serve(listener, server.Server)
}

// serve runs until SIGINT or SIGTERM, then drains. Both signals exit 0: the
// black-box test that stops the server with INT asserts a clean status,
// and a server that reported failure for an ordinary shutdown would be wrong
// in exactly the way a supervisor notices.
func serve(listener net.Listener, handler http.Handler) int {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	return serveUntil(listener, handler, stop)
}

// serveUntil is serve with the stop signal supplied, so the drain is testable
// without signalling the test process.
func serveUntil(listener net.Listener, handler http.Handler, stop <-chan os.Signal) int {
	httpServer := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	// Shutdown waits for handlers but never cancels them, and an /events
	// stream only returns when told to, so the drain would otherwise run out
	// its whole timeout on any open stream.
	if streams, ok := handler.(interface{ CloseStreams() }); ok {
		httpServer.RegisterOnShutdown(streams.CloseStreams)
	}
	done := make(chan error, 1)
	go func() { done <- httpServer.Serve(listener) }()

	select {
	case err := <-done:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintln(os.Stderr, "tasks-api: "+err.Error())
			return 1
		}
		return 0
	case <-stop:
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdown)
		return 0
	}
}

// buildServer wires the shared application facade, the checked reader, and the
// changeset seam onto one store pair.
//
// Every one of the three builds a FRESH store per call. That is the whole of
// this surface's concurrency design: two simultaneous requests never share a
// store value, and the coordination that does matter — the file lock, the
// post-write validation, the revision precondition — lives inside the store
// where one process's threads and a second process's CLI are equally covered.
func buildServer(paths config.Paths, env determinism.Env, port int, log io.Writer) (*engine, error) {
	writeOptions := store.Options{
		JournalDir: journal.DirFor(paths.Org, env),
		Device:     updatestamp.Device(env),
		MaxDepth:   paths.MaxDepth,
		Modes:      paths.Modes(),
	}
	if clock := determinism.Clock(env); clock != nil {
		writeOptions.Now = clock
	}
	if sequence, err := determinism.SharedIDSource(env); err == nil && sequence != nil {
		writeOptions.IDSource = sequence.Call
	}
	newStore := func() *store.Store {
		options := writeOptions
		// One coalescing scope per REQUEST, not per process: the API's writes
		// are unrelated to each other even when they arrive milliseconds apart,
		// and a shared scope would let one client's edit extend another's undo
		// step.
		options.CoalesceScope = ""
		return store.NewWriter(paths.Org, paths.Archive, options)
	}

	temporalContext := func() temporal.Context {
		built, err := temporal.NewContext(time.Now().UTC(), paths.Timezone, paths.TimeFormat)
		if err != nil {
			return temporal.Context{Now: time.Now().UTC(), Timezone: time.UTC, TimezoneID: "Etc/UTC"}
		}
		return built
	}
	queryOptions := []taskquery.Option{
		taskquery.WithLinkConfig(paths.Links, paths.LinkSystems),
		taskquery.WithDocLinkPatterns(paths.DocLinkPatterns),
		taskquery.WithUrgentDays(paths.UrgentDays),
	}

	app, err := application.New(application.Options{
		Factory:          func() application.Store { return newStore() },
		TemporalContext:  temporalContext,
		HostContext:      paths.HostContext,
		QueryOptions:     queryOptions,
		LinkShorthands:   paths.Links,
		LinkSystems:      paths.LinkSystems,
		DocLinkPatterns:  paths.DocLinkPatterns,
		DelegationAgents: paths.DelegationAgents,
	})
	if err != nil {
		return nil, err
	}

	server, err := api.New(api.Options{
		App:             app,
		Read:            api.NewStoreReader(newStore, temporalContext, queryOptions...),
		Ready:           api.NewStoreReadiness(newStore),
		Changesets:      func() api.Changesets { return newStore() },
		TemporalContext: temporalContext,
		QueryOptions:    queryOptions,
		Port:            port,
		MaxDepth:        paths.MaxDepth,
		Timezone:        paths.Timezone,
		TimeFormat:      paths.TimeFormat,
		DateOrder:       paths.DateOrder,
		Logger:          log,
	})
	if err != nil {
		return nil, err
	}
	return &engine{Server: server, app: app}, nil
}

// printPaths is a local startup probe. Paths must never enter HTTP responses.
func printPaths(out io.Writer, paths config.Paths) error {
	result := struct {
		Configured bool   `json:"configured"`
		Partial    bool   `json:"partial"`
		File       string `json:"file,omitempty"`
		Archive    string `json:"archive,omitempty"`
	}{Configured: paths.Configured}
	if paths.Configured {
		result.File, result.Archive = paths.Org, paths.Archive
	} else {
		result.Partial = paths.Sources["org"] != "default" || paths.Sources["archive"] != "default"
	}
	return json.NewEncoder(out).Encode(result)
}
