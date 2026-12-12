// Package cmd holds the run modes of the binary as cobra commands.
package cmd

import (
	"log/slog"
	"os"
	"strconv"

	"github.com/spf13/cobra"
)

var root = &cobra.Command{
	Use:           "alert-engine",
	Short:         "Real-time alert engine on Twelve Data: stream and daily rules, exactly-once alerts",
	SilenceUsage:  true,
	SilenceErrors: true,
}

// Execute runs the command line.
func Execute() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})))
	if err := root.Execute(); err != nil {
		slog.Error(err.Error())
		os.Exit(1)
	}
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return n
	}
	return def
}
