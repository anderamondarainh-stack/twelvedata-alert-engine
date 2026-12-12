package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"tdalert/app"
	"tdalert/app/lab"
)

func init() {
	var cfg lab.Config
	var asJSON bool
	c := &cobra.Command{
		Use:   "chaos",
		Short: "Replay a synthetic market with injected failures and audit every alert against an oracle",
		Long: "Runs the chaos lab from the command line: a seeded market is replayed into a real engine\n" +
			"while it is killed, its journal torn, requests retried, reordered and sent concurrently,\n" +
			"and rules are added and removed. An independent oracle says which alerts must exist.\n" +
			"Exits non-zero if a single alert is lost, duplicated or extra.",
		RunE: func(*cobra.Command, []string) error {
			rep, err := lab.NewRunner(app.BootLab).Run(cfg)
			if err != nil {
				return err
			}
			if asJSON {
				out, _ := json.MarshalIndent(rep, "", "  ")
				fmt.Println(string(out))
			} else {
				printReport(rep)
			}
			if !rep.Clean() {
				return errors.New("chaos run found violations")
			}
			return nil
		},
	}
	c.Flags().Int64Var(&cfg.Seed, "seed", 1, "seed of the market, the rules and the failures")
	c.Flags().IntVar(&cfg.Ticks, "ticks", 120_000, "ticks to replay")
	c.Flags().IntVar(&cfg.Symbols, "symbols", 8, "symbols in the synthetic market")
	c.Flags().IntVar(&cfg.Rules, "rules", 120, "rules alive at the start")
	c.Flags().IntVar(&cfg.Kills, "kills", 6, "times the engine is killed and restarted mid-stream")
	c.Flags().BoolVar(&asJSON, "json", false, "print the report as JSON")
	root.AddCommand(c)
}

func printReport(r lab.Report) {
	fmt.Fprintf(os.Stdout, `chaos run  seed=%d
  market     %d ticks, %d symbols, %d batches, %.0f ticks/s
  rules      %d alive at the end, %d added and %d deleted mid-run
  chaos      %d kills (%d with a torn journal write), %d retried batches,
             %d out-of-order batches, %d concurrent requests
  audit      %d alerts expected by the oracle, %d stored by the engine
             lost=%d  duplicated=%d  extra=%d  bad_rejections=%d
  latency    ack p50 %.2f ms, p99 %.2f ms (request in -> all ticks evaluated, alerts durable)
  verdict    %s  (%d ms)
`,
		r.Config.Seed, r.TicksSent, r.Config.Symbols, r.Batches, r.TicksPerSec,
		r.RulesLive, r.RulesAdded, r.RulesGone,
		r.Kills, r.TornWrites, r.Retries, r.OutOfOrder, r.ConcurrentRequests,
		r.Expected, r.Got, r.Lost, r.Duplicated, r.Extra, r.BadRejection,
		r.AckP50Ms, r.AckP99Ms, r.Verdict, r.ElapsedMs)
	if r.Error != "" {
		fmt.Fprintln(os.Stdout, "  error     ", r.Error)
	}
}
