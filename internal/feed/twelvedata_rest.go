package feed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"tdalert/internal/model"
)

// TwelveDataREST polls GET /price for a batch of symbols, pacing requests so
// it never exceeds CreditsPerMin (1 credit per symbol per call; Basic = 8/min,
// 800/day). Fallback for when no streaming feed is available.
// The API key goes in the Authorization header so it never leaks into URLs or
// error messages.
type TwelveDataREST struct {
	APIKey        string
	Symbols       []string
	CreditsPerMin int
	BaseURL       string
	Client        *http.Client
}

// Interval returns the polling period that respects the credit budget (+10%).
func (p TwelveDataREST) Interval() time.Duration {
	c := p.CreditsPerMin
	if c <= 0 {
		c = 8
	}
	n := len(p.Symbols)
	if n == 0 {
		n = 1
	}
	return time.Duration(float64(time.Minute) * float64(n) / float64(c) * 1.1)
}

// Run polls until ctx is cancelled.
func (p TwelveDataREST) Run(ctx context.Context, ingest IngestFunc) error {
	if p.APIKey == "" {
		return errors.New("twelvedata: TD_API_KEY is empty")
	}
	if len(p.Symbols) == 0 {
		return errors.New("twelvedata: no symbols")
	}
	if p.BaseURL == "" {
		p.BaseURL = "https://api.twelvedata.com"
	}
	if p.Client == nil {
		p.Client = &http.Client{Timeout: 10 * time.Second}
	}
	tk := time.NewTicker(p.Interval())
	defer tk.Stop()
	for {
		if err := p.poll(ctx, ingest); err != nil {
			log.Printf("twelvedata poll: %v", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tk.C:
		}
	}
}

type tdPrice struct {
	Price   json.Number `json:"price"`
	Status  string      `json:"status"`
	Code    int         `json:"code"`
	Message string      `json:"message"`
}

func (p TwelveDataREST) poll(ctx context.Context, ingest IngestFunc) error {
	u := p.BaseURL + "/price?symbol=" + url.QueryEscape(strings.Join(p.Symbols, ","))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "apikey "+p.APIKey)
	resp, err := p.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	now := time.Now()
	var top tdPrice
	if err := json.Unmarshal(body, &top); err == nil && top.Status == "error" {
		return fmt.Errorf("api error %d: %s", top.Code, top.Message)
	}
	if len(p.Symbols) == 1 {
		return emitPrice(p.Symbols[0], top, now, ingest)
	}
	var many map[string]tdPrice
	if err := json.Unmarshal(body, &many); err != nil {
		return err
	}
	for sym, one := range many {
		if err := emitPrice(sym, one, now, ingest); err != nil {
			log.Printf("twelvedata %s: %v", sym, err)
		}
	}
	return nil
}

func emitPrice(sym string, one tdPrice, now time.Time, ingest IngestFunc) error {
	if one.Status == "error" {
		return fmt.Errorf("api error %d: %s", one.Code, one.Message)
	}
	f, err := one.Price.Float64()
	if err != nil {
		return err
	}
	ingest(model.Tick{Symbol: sym, Price: f, EventTime: now, ReceivedAt: now})
	return nil
}
