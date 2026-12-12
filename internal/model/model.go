// Package model holds the domain types shared by the engine, feeds and API.
package model

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"time"
)

// idRe keeps client-supplied IDs safe to embed in SSE fields and headers.
var idRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Tick is one price update for one symbol.
type Tick struct {
	Symbol     string    `json:"symbol"`
	Price      float64   `json:"price"`
	Volume     float64   `json:"volume,omitempty"`
	Seq        uint64    `json:"seq,omitempty"` // optional per-symbol sequence from the feed
	EventTime  time.Time `json:"ts"`            // exchange/feed timestamp
	ReceivedAt time.Time `json:"-"`             // when we read it off the wire (latency origin)
}

// Condition is the kind of signal a rule watches for.
type Condition string

const (
	CondAbove   Condition = "price_above"
	CondBelow   Condition = "price_below"
	CondPctMove Condition = "pct_move" // |change| over WindowSec >= Threshold percent
)

// Trigger decides when a true condition produces an alert.
type Trigger string

const (
	// TriggerCross fires only on a false->true transition (default).
	TriggerCross Trigger = "cross"
	// TriggerLevel also fires if the condition is already true on the first tick seen.
	TriggerLevel Trigger = "level"
)

// Rule is a signal a user subscribed to.
type Rule struct {
	ID            string    `json:"id"`
	UserID        string    `json:"user_id,omitempty"`
	Symbol        string    `json:"symbol"`
	Condition     Condition `json:"condition"`
	Threshold     float64   `json:"threshold"`
	WindowSec     int       `json:"window_sec,omitempty"`
	Trigger       Trigger   `json:"trigger,omitempty"`
	HysteresisPct float64   `json:"hysteresis_pct,omitempty"` // re-arm band, in percent of threshold
	Once          bool      `json:"once,omitempty"`           // delete the rule after the first alert
	CreatedAt     time.Time `json:"created_at"`
}

// Validate checks the rule and fills defaults.
func (r *Rule) Validate() error {
	if r.Symbol == "" {
		return errors.New("symbol is required")
	}
	if r.ID != "" && !idRe.MatchString(r.ID) {
		return errors.New("id must match [A-Za-z0-9_-]{1,64}")
	}
	switch r.Condition {
	case CondAbove, CondBelow:
		if r.Threshold <= 0 {
			return errors.New("threshold must be > 0")
		}
	case CondPctMove:
		if r.Threshold <= 0 {
			return errors.New("threshold (percent) must be > 0")
		}
		if r.WindowSec <= 0 {
			return errors.New("window_sec must be > 0 for pct_move")
		}
	default:
		return fmt.Errorf("unknown condition %q", r.Condition)
	}
	switch r.Trigger {
	case "":
		r.Trigger = TriggerCross
	case TriggerCross, TriggerLevel:
	default:
		return fmt.Errorf("unknown trigger %q", r.Trigger)
	}
	if r.HysteresisPct < 0 || r.HysteresisPct >= 100 {
		return errors.New("hysteresis_pct must be in [0,100)")
	}
	return nil
}

// Alert is one fired signal. ID is deterministic (rule ID + fire number) so it
// doubles as the idempotency key for delivery: retries never create duplicates.
type Alert struct {
	ID        string    `json:"id"`
	RuleID    string    `json:"rule_id"`
	UserID    string    `json:"user_id,omitempty"`
	Symbol    string    `json:"symbol"`
	Condition Condition `json:"condition"`
	Threshold float64   `json:"threshold"`
	Price     float64   `json:"price"`
	Observed  float64   `json:"observed"` // price, or percent move for pct_move
	TickTime  time.Time `json:"tick_time"`
	FiredAt   time.Time `json:"fired_at"`
	LatencyMs float64   `json:"latency_ms"` // ReceivedAt -> FiredAt
}

// NewID returns a random 16-hex-char identifier.
func NewID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}
