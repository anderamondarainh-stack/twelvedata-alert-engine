package cmd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/spf13/cobra"

	"tdalert/app"
	"tdalert/app/lab"
	"tdalert/app/web"
)

type serveFlags struct {
	addr    string
	dataDir string
	shards  int
	credits int
}

func (f *serveFlags) register(c *cobra.Command) {
	c.Flags().StringVar(&f.addr, "addr", ":"+env("PORT", "8080"), "listen address (env PORT)")
	c.Flags().StringVar(&f.dataDir, "data", env("DATA_DIR", "data"), "directory of the journal (env DATA_DIR)")
	c.Flags().IntVar(&f.shards, "shards", envInt("SHARDS", 8), "evaluation goroutines (env SHARDS)")
	c.Flags().IntVar(&f.credits, "credits", envInt("TD_CREDITS_PER_MIN", 610), "Twelve Data credits per minute (env TD_CREDITS_PER_MIN)")
}

func (f *serveFlags) config() app.Config {
	return app.Config{DataDir: f.dataDir, APIKey: env("TD_API_KEY", ""), CreditsPerMinute: f.credits, Shards: f.shards}
}

func init() {
	var f serveFlags
	c := &cobra.Command{
		Use:   "serve",
		Short: "Run the engine: HTTP API, UI, live stream (with TD_API_KEY) and daily rules",
		RunE:  func(*cobra.Command, []string) error { return serve(f, nil) },
	}
	f.register(c)
	root.AddCommand(c)
}

// serve runs the engine until SIGINT/SIGTERM. ready, if set, runs once the
// engine is restored and before it starts listening.
func serve(f serveFlags, ready func(ctx context.Context, a *app.App, runner *lab.Runner)) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	a, err := app.New(f.config())
	if err != nil {
		return err
	}
	runner := lab.NewRunner(app.BootLab)
	router := a.Router(
		func(r gin.IRouter) { lab.NewController(runner).Register(r) },
		web.Register,
	)
	a.Run(ctx)
	if ready != nil {
		ready(ctx, a, runner)
	}

	srv := &http.Server{Addr: f.addr, Handler: router, ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout: 60 * time.Second, IdleTimeout: 2 * time.Minute}
	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	slog.Info("listening", "addr", f.addr, "ui", fmt.Sprintf("http://localhost%s/", f.addr), "data", f.dataDir)

	select {
	case err := <-failed:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdown)
	return a.Close()
}
