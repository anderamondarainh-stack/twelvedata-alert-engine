package app

import (
	"time"

	"tdalert/app/alert"
	"tdalert/app/lab"
	"tdalert/app/market"
)

// labInstance lets the chaos lab drive a whole engine through the services
// the HTTP controllers use.
type labInstance struct{ app *App }

// BootLab starts an isolated engine for the chaos lab: same code as the
// served one, its own data directory, no market data connection.
func BootLab(dataDir string) (lab.Instance, error) {
	a, err := New(Config{DataDir: dataDir, Shards: 4, AlertsPerUser: 5_000_000})
	if err != nil {
		return nil, err
	}
	return &labInstance{a}, nil
}

func (l *labInstance) CreateRule(user string, body []byte) (string, error) {
	r, err := l.app.Rules.Create(user, body)
	if err != nil {
		return "", err
	}
	return r.ID, nil
}

func (l *labInstance) DeleteRule(user, id string) error { return l.app.Rules.Delete(user, id) }

func (l *labInstance) Ticks(ticks []market.Tick) error { return l.app.Eval.Apply(ticks) }

func (l *labInstance) Alerts(user string) []alert.Alert {
	return l.app.Alerts.Since(user, time.Time{}, 0)
}

func (l *labInstance) Kill() { l.app.Kill() }
