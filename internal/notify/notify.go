// Package notify delivers alerts exactly once per alert ID, with retries.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"tdalert/internal/metrics"
	"tdalert/internal/model"
)

// Sender delivers one alert to one channel. It must be safe for concurrent use.
type Sender interface {
	Name() string
	Send(ctx context.Context, a model.Alert) error
}

// Dispatcher dedupes alerts by ID and fans them out to every Sender.
type Dispatcher struct {
	in      chan model.Alert
	senders []Sender
	m       *metrics.Metrics

	mu   sync.Mutex
	seen map[string]time.Time
	ttl  time.Duration

	recentMu  sync.Mutex
	recent    []model.Alert
	recentMax int
}

// NewDispatcher creates a dispatcher with an input buffer of buf alerts.
func NewDispatcher(buf int, m *metrics.Metrics, senders ...Sender) *Dispatcher {
	if buf < 1 {
		buf = 1024
	}
	return &Dispatcher{
		in:        make(chan model.Alert, buf),
		senders:   senders,
		m:         m,
		seen:      make(map[string]time.Time),
		ttl:       24 * time.Hour,
		recentMax: 500,
	}
}

// Emit queues an alert. It blocks when the buffer is full: alerts are never dropped.
func (d *Dispatcher) Emit(a model.Alert) { d.in <- a }

// firstTime records id and reports whether it is new.
func (d *Dispatcher) firstTime(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.seen[id]; ok {
		return false
	}
	d.seen[id] = time.Now()
	return true
}

// Start launches the delivery workers and the dedupe janitor.
func (d *Dispatcher) Start(ctx context.Context, workers int) {
	if workers < 1 {
		workers = 1
	}
	for i := 0; i < workers; i++ {
		go d.worker(ctx)
	}
	go d.janitor(ctx)
}

func (d *Dispatcher) worker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case a := <-d.in:
			if !d.firstTime(a.ID) {
				d.m.AlertsDeduped.Add(1)
				continue
			}
			d.remember(a)
			ok := true
			for _, s := range d.senders {
				if err := sendWithRetry(ctx, s, a); err != nil {
					ok = false
					d.m.DeliveryErrors.Add(1)
					log.Printf("deliver %s via %s: %v", a.ID, s.Name(), err)
				}
			}
			if ok {
				d.m.AlertsDelivered.Add(1)
			}
		}
	}
}

func sendWithRetry(ctx context.Context, s Sender, a model.Alert) error {
	var err error
	backoff := 50 * time.Millisecond
	for attempt := 0; attempt < 4; attempt++ {
		if err = s.Send(ctx, a); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
		backoff *= 2
	}
	return err
}

func (d *Dispatcher) janitor(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			d.mu.Lock()
			for id, at := range d.seen {
				if now.Sub(at) > d.ttl {
					delete(d.seen, id)
				}
			}
			d.mu.Unlock()
		}
	}
}

func (d *Dispatcher) remember(a model.Alert) {
	d.recentMu.Lock()
	d.recent = append(d.recent, a)
	if len(d.recent) > d.recentMax {
		d.recent = append(d.recent[:0], d.recent[len(d.recent)-d.recentMax:]...)
	}
	d.recentMu.Unlock()
}

// Recent returns up to n most recent alerts, newest first.
func (d *Dispatcher) Recent(n int) []model.Alert {
	d.recentMu.Lock()
	defer d.recentMu.Unlock()
	if n <= 0 || n > len(d.recent) {
		n = len(d.recent)
	}
	out := make([]model.Alert, 0, n)
	for i := len(d.recent) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, d.recent[i])
	}
	return out
}

// LogSender prints alerts to the process log.
type LogSender struct{}

func (LogSender) Name() string { return "log" }

func (LogSender) Send(_ context.Context, a model.Alert) error {
	log.Printf("ALERT %s %s %s thr=%.4f price=%.4f obs=%.4f lat=%.2fms",
		a.ID, a.Symbol, a.Condition, a.Threshold, a.Price, a.Observed, a.LatencyMs)
	return nil
}

// WebhookSender POSTs the alert as JSON with an Idempotency-Key header.
type WebhookSender struct {
	URL    string
	Client *http.Client
}

// NewWebhookSender returns a sender with a short timeout.
func NewWebhookSender(url string) *WebhookSender {
	return &WebhookSender{URL: url, Client: &http.Client{Timeout: 3 * time.Second}}
}

func (w *WebhookSender) Name() string { return "webhook" }

func (w *WebhookSender) Send(ctx context.Context, a model.Alert) error {
	body, err := json.Marshal(a)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", a.ID)
	resp, err := w.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("webhook status %d", resp.StatusCode)
	}
	return nil
}

// Broker fans alerts out to SSE subscribers. Slow subscribers miss alerts
// rather than blocking delivery (they can re-sync from GET /alerts).
type Broker struct {
	mu   sync.Mutex
	subs map[chan model.Alert]struct{}
}

// NewBroker returns an empty broker.
func NewBroker() *Broker { return &Broker{subs: make(map[chan model.Alert]struct{})} }

func (b *Broker) Name() string { return "sse" }

func (b *Broker) Send(_ context.Context, a model.Alert) error {
	b.mu.Lock()
	for ch := range b.subs {
		select {
		case ch <- a:
		default:
		}
	}
	b.mu.Unlock()
	return nil
}

// Subscribe returns a channel of alerts and a cancel func.
func (b *Broker) Subscribe() (<-chan model.Alert, func()) {
	ch := make(chan model.Alert, 256)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		delete(b.subs, ch)
		b.mu.Unlock()
	}
}
