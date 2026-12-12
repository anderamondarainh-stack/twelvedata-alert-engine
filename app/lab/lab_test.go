package lab_test

import (
	"testing"
	"time"

	"tdalert/app"
	"tdalert/app/lab"
)

// The engine must agree with the oracle on every alert while it is killed,
// its journal torn, requests retried, reordered and sent concurrently, and
// rules come and go. Each seed is a different market and a different set of
// failures.
func TestChaosRunsAreClean(t *testing.T) {
	ticks := 12_000
	if testing.Short() {
		ticks = 3_000
	}
	for seed := int64(1); seed <= 4; seed++ {
		rep, err := lab.NewRunner(app.BootLab).Run(lab.Config{Seed: seed, Ticks: ticks, Symbols: 5, Rules: 50, Kills: 4})
		if err != nil {
			t.Fatal(err)
		}
		if !rep.Clean() {
			t.Errorf("seed %d: lost=%d duplicated=%d extra=%d bad_rejections=%d error=%q",
				seed, rep.Lost, rep.Duplicated, rep.Extra, rep.BadRejection, rep.Error)
		}
		if rep.Expected == 0 || rep.Kills != 4 || rep.OutOfOrder == 0 || rep.ConcurrentRequests == 0 {
			t.Errorf("seed %d exercised too little: %+v", seed, rep)
		}
	}
}

func TestOnlyOneRunAtATime(t *testing.T) {
	r := lab.NewRunner(app.BootLab)
	if err := r.Start(lab.Config{Ticks: 5_000}); err != nil {
		t.Fatal(err)
	}
	if err := r.Start(lab.Config{}); err != lab.ErrBusy {
		t.Errorf("second start = %v, want ErrBusy", err)
	}
	for !r.Snapshot().Done {
		time.Sleep(10 * time.Millisecond)
	}
}
