// Package rule owns alert rules: the condition language (operands, operators,
// groups), validation, storage and the CRUD API.
package rule

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"tdalert/app/httpx"
	"tdalert/app/market"
)

// Journal record kinds owned by this package.
const (
	KindRule   = "rule"
	KindDelete = "rule_del"
)

// Rule kinds: which clock evaluates the rule.
const (
	Stream = "stream" // every tick of its symbols
	Daily  = "daily"  // every closed daily candle
)

// Rule is one user's rule.
type Rule struct {
	ID        string          `json:"rule_id"`
	UserID    string          `json:"user_id"`
	Name      string          `json:"name"`
	Symbols   []string        `json:"symbols"`
	Condition json.RawMessage `json:"condition"`
	Kind      string          `json:"kind"`
	CreatedAt httpx.Time      `json:"created_at"`

	*Compiled `json:"-"`
}

// Deleted is the journal record of a removed rule.
type Deleted struct {
	UserID string `json:"user_id"`
	RuleID string `json:"rule_id"`
}

// Backtestable reports whether the rule can run over daily candles: rules on
// price alone can (price is then the daily close), stream indicators cannot.
func (r *Rule) Backtestable() bool { return len(r.Needs.Stream) == 0 }

// Limits that keep one caller of a public API from spending everyone's
// market data budget: every live symbol is a subscription and credits.
const (
	MaxSymbols      = 100
	MaxRulesPerUser = 2_000
)

// ValidationError is a problem with the request that the caller can fix.
type ValidationError struct{ msg string }

func (e *ValidationError) Error() string { return e.msg }

func invalid(format string, a ...any) error { return &ValidationError{fmt.Sprintf(format, a...)} }

// ErrNotFound is returned for a rule that does not exist for that user.
var ErrNotFound = errors.New("rule not found")

// Listener is told when rules come and go. The stream engine and the daily
// worker are listeners; each takes the kinds it evaluates.
type Listener interface {
	RuleAdded(r *Rule)
	RuleRemoved(r *Rule)
}

// Appender is the part of the journal this package needs.
type Appender interface {
	Append(kind string, v any) error
}

// Service validates, stores and announces rules.
type Service struct {
	journal Appender
	// seq orders rule changes against eval ticks, so replaying the journal
	// after a restart applies them in the order they originally happened.
	seq       sync.Locker
	listeners []Listener

	mu     sync.RWMutex
	byUser map[string][]*Rule
}

// NewService creates the rule service.
func NewService(seq sync.Locker) *Service {
	return &Service{seq: seq, byUser: make(map[string][]*Rule)}
}

// SetJournal attaches the journal once it is open.
func (s *Service) SetJournal(j Appender) { s.journal = j }

// Subscribe adds a listener. Call before any rule exists.
func (s *Service) Subscribe(l Listener) { s.listeners = append(s.listeners, l) }

var symbolPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:/._ -]{0,39}$`)

// Parse validates a rule body. The returned rule has no ID or owner yet.
func Parse(body []byte) (*Rule, error) {
	var in struct {
		Name      json.RawMessage `json:"name"`
		Symbols   json.RawMessage `json:"symbols"`
		Condition json.RawMessage `json:"condition"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(&in); err != nil {
		return nil, invalid(`body: invalid JSON (%v); send {"name": "...", "symbols": ["EUR/USD"], "condition": {...}}`, err)
	}
	if dec.More() {
		return nil, invalid("body: must be a single JSON object")
	}
	r := &Rule{Condition: in.Condition}
	if len(in.Name) > 0 && string(in.Name) != "null" {
		if err := json.Unmarshal(in.Name, &r.Name); err != nil || len(r.Name) > 200 {
			return nil, invalid("name: must be a string of at most 200 characters")
		}
	}
	var symbols []string
	if err := json.Unmarshal(in.Symbols, &symbols); err != nil && len(in.Symbols) > 0 {
		return nil, invalid(`symbols: must be an array of strings, for example ["EUR/USD", "BTC/USD"]`)
	}
	if len(symbols) == 0 {
		return nil, invalid(`symbols: at least one symbol is required, for example ["EUR/USD"]`)
	}
	if len(symbols) > MaxSymbols {
		return nil, invalid("symbols: at most %d symbols per rule; split the list over several rules", MaxSymbols)
	}
	seen := make(map[string]bool, len(symbols))
	for i, sym := range symbols {
		sym = strings.TrimSpace(sym)
		if !symbolPattern.MatchString(sym) {
			return nil, invalid("symbols[%d]: %q is not a valid symbol", i, sym)
		}
		if !seen[sym] {
			seen[sym] = true
			r.Symbols = append(r.Symbols, sym)
		}
	}
	compiled, err := Compile(in.Condition)
	if err != nil {
		return nil, &ValidationError{err.Error()}
	}
	r.Compiled = compiled
	r.Kind = Stream
	if len(compiled.Needs.Daily) > 0 || len(compiled.Needs.Fields) > 0 {
		r.Kind = Daily
		for i, sym := range r.Symbols {
			if market.IsEval(sym) {
				return nil, invalid("symbols[%d]: %s only receives ticks from POST /eval/ticks and has no daily candles or fundamentals; "+
					"use price and stream-interval indicators with it", i, sym)
			}
		}
	}
	return r, nil
}

// Create validates and stores a new rule for the user.
func (s *Service) Create(user string, body []byte) (*Rule, error) {
	r, err := Parse(body)
	if err != nil {
		return nil, err
	}
	var id [6]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	r.ID = "r_" + hex.EncodeToString(id[:])
	r.UserID = user
	r.CreatedAt = httpx.Time{Time: time.Now().UTC()}

	s.seq.Lock()
	defer s.seq.Unlock()
	if len(s.List(user)) >= MaxRulesPerUser {
		return nil, invalid("user %q already has %d rules, the maximum; delete some first", user, MaxRulesPerUser)
	}
	if s.journal != nil {
		if err := s.journal.Append(KindRule, r); err != nil {
			return nil, err
		}
	}
	s.add(r)
	return r, nil
}

// Restore loads a rule read from the journal.
func (s *Service) Restore(r *Rule) error {
	compiled, err := Compile(r.Condition)
	if err != nil {
		return fmt.Errorf("rule %s no longer compiles: %w", r.ID, err)
	}
	r.Compiled = compiled
	s.add(r)
	return nil
}

func (s *Service) add(r *Rule) {
	s.mu.Lock()
	s.byUser[r.UserID] = append(s.byUser[r.UserID], r)
	s.mu.Unlock()
	for _, l := range s.listeners {
		l.RuleAdded(r)
	}
}

// Delete removes a rule. Its alerts stay.
func (s *Service) Delete(user, id string) error {
	s.seq.Lock()
	defer s.seq.Unlock()
	if _, err := s.Get(user, id); err != nil {
		return err
	}
	if s.journal != nil {
		if err := s.journal.Append(KindDelete, Deleted{UserID: user, RuleID: id}); err != nil {
			return err
		}
	}
	s.Remove(user, id)
	return nil
}

// Remove drops a rule without journaling; replay uses it directly.
func (s *Service) Remove(user, id string) {
	s.mu.Lock()
	list := s.byUser[user]
	var gone *Rule
	for i, r := range list {
		if r.ID == id {
			gone = r
			s.byUser[user] = append(list[:i:i], list[i+1:]...)
			break
		}
	}
	if len(s.byUser[user]) == 0 {
		delete(s.byUser, user)
	}
	s.mu.Unlock()
	if gone == nil {
		return
	}
	for _, l := range s.listeners {
		l.RuleRemoved(gone)
	}
}

// Get returns one rule of a user.
func (s *Service) Get(user, id string) (*Rule, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, r := range s.byUser[user] {
		if r.ID == id {
			return r, nil
		}
	}
	return nil, ErrNotFound
}

// List returns the user's rules, oldest first.
func (s *Service) List(user string) []*Rule {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]*Rule{}, s.byUser[user]...)
}

// Count returns the number of rules and of users that own at least one.
func (s *Service) Count() (rules, users int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, l := range s.byUser {
		rules += len(l)
	}
	return rules, len(s.byUser)
}
