// Package alert owns fired alerts: their identity, storage and the API that
// lists them.
package alert

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tdalert/app/httpx"
	"tdalert/app/market"
)

// Journal record kinds owned by this package.
const (
	KindFire  = "fire"
	KindClear = "clear"
)

// DailyPrefix starts the ID of alerts fired by daily rules.
const DailyPrefix = "d_"

// NewDailyID is the identity of a daily rule firing on one candle.
func NewDailyID(ruleID, symbol string, day time.Time) string {
	return DailyPrefix + NewID(ruleID, symbol, day, 0)[2:]
}

// Alert is one firing of one rule on one symbol.
type Alert struct {
	ID          string             `json:"alert_id"`
	RuleID      string             `json:"rule_id"`
	UserID      string             `json:"user_id"`
	Symbol      string             `json:"symbol"`
	TriggeredAt httpx.Time         `json:"triggered_at"`
	DetectedAt  httpx.Time         `json:"detected_at"`
	Values      map[string]float64 `json:"values"`
}

// Cleared records that a rule's condition went back to false on a symbol, so
// after a restart the rule is armed again instead of staying "already fired".
type Cleared struct {
	RuleID string `json:"rule_id"`
	Symbol string `json:"symbol"`
}

// NewID derives the alert identity from what fired and when it fired. The
// same firing always gets the same ID, which is what makes replaying eval
// ticks after a restart idempotent: a regenerated alert is recognised as one
// that already exists. nth tells apart firings of one rule on ticks that
// carry the very same timestamp (fire, clear and fire again within one
// instant): it is 0 for the first of them.
func NewID(ruleID, symbol string, triggeredAt time.Time, nth int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d\x00%d", ruleID, symbol, triggeredAt.UnixNano(), nth)))
	return "a_" + hex.EncodeToString(sum[:10])
}

// Appender is the part of the journal this package needs.
type Appender interface {
	Append(kind string, v any) error
}

// Service records firings durably and serves them back.
type Service struct {
	journal Appender
	perUser int

	mu     sync.RWMutex
	byUser map[string][]Alert
	// known holds every alert ID found in the journal while eval ticks are
	// being replayed after a restart; nil the rest of the time.
	known map[string]struct{}
	// daily holds the IDs of alerts fired by daily rules. A daily firing is
	// journaled as two records (the alert, then the rule's progress), so a
	// kill between them makes the worker see that day again; this set turns
	// the second attempt into a no-op. It grows by one entry per daily
	// alert, not per tick.
	daily map[string]struct{}

	replaying atomic.Bool
	total     atomic.Int64
	// OnFire, if set, observes every new alert (the dashboard feed).
	OnFire func(Alert)
}

// NewService creates the alert store. perUser bounds the alerts kept in
// memory for each user; older ones stay in the journal only.
func NewService(journal Appender, perUser int) *Service {
	return &Service{journal: journal, perUser: perUser, byUser: make(map[string][]Alert),
		known: make(map[string]struct{}), daily: make(map[string]struct{})}
}

// Restore loads an alert read from the journal.
func (s *Service) Restore(a Alert) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, dup := s.known[a.ID]; dup {
		return
	}
	s.known[a.ID] = struct{}{}
	if strings.HasPrefix(a.ID, DailyPrefix) {
		s.daily[a.ID] = struct{}{}
	}
	s.store(a)
}

// SetJournal attaches the journal once it is open; until then nothing is
// written, which is exactly what replay needs.
func (s *Service) SetJournal(j Appender) { s.journal = j }

// BeginReplay marks the start of eval-tick replay: firings that are already
// known are dropped, new ones (the process died between the tick and its
// alert) are recorded.
func (s *Service) BeginReplay() { s.replaying.Store(true) }

// EndReplay returns to normal operation and frees the ID set.
func (s *Service) EndReplay() {
	s.replaying.Store(false)
	s.mu.Lock()
	s.known = nil
	s.mu.Unlock()
}

// Fire records a new alert: journal first, memory second, so an alert that
// can be read from the API is always durable.
func (s *Service) Fire(a Alert) {
	if s.replaying.Load() {
		s.mu.RLock()
		_, dup := s.known[a.ID]
		s.mu.RUnlock()
		if dup {
			return
		}
	}
	if s.journal != nil {
		if err := s.journal.Append(KindFire, a); err != nil {
			slog.Error("alert not persisted", "alert_id", a.ID, "err", err)
		}
	}
	s.mu.Lock()
	if s.known != nil {
		s.known[a.ID] = struct{}{}
	}
	s.store(a)
	s.mu.Unlock()
	if s.OnFire != nil {
		s.OnFire(a)
	}
}

// FireOnce records an alert of a daily rule unless that exact firing was
// already recorded. It reports whether the alert is new.
func (s *Service) FireOnce(a Alert) bool {
	s.mu.Lock()
	_, dup := s.daily[a.ID]
	s.daily[a.ID] = struct{}{}
	s.mu.Unlock()
	if dup {
		return false
	}
	s.Fire(a)
	return true
}

// Clear records that a rule is armed again. Eval symbols skip it: their rule
// state is rebuilt by replaying their ticks.
func (s *Service) Clear(ruleID, symbol string) {
	if s.replaying.Load() || market.IsEval(symbol) || s.journal == nil {
		return
	}
	if err := s.journal.Append(KindClear, Cleared{RuleID: ruleID, Symbol: symbol}); err != nil {
		slog.Error("rule state not persisted", "rule_id", ruleID, "err", err)
	}
}

// store appends under s.mu, keeping each user's list ordered by detected_at.
func (s *Service) store(a Alert) {
	list := s.byUser[a.UserID]
	if n := len(list); n > 0 && a.DetectedAt.Before(list[n-1].DetectedAt.Time) {
		a.DetectedAt = list[n-1].DetectedAt
	}
	if len(list) >= 2*s.perUser {
		list = append(list[:0], list[len(list)-s.perUser:]...)
	}
	s.byUser[a.UserID] = append(list, a)
	s.total.Add(1)
}

// Since returns the user's alerts detected at or after since, oldest first.
func (s *Service) Since(user string, since time.Time, limit int) []Alert {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.byUser[user]
	i := sort.Search(len(list), func(i int) bool { return !list[i].DetectedAt.Before(since) })
	out := list[i:]
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return append([]Alert{}, out...)
}

// Total is the number of alerts recorded since the journal began.
func (s *Service) Total() int64 { return s.total.Load() }
