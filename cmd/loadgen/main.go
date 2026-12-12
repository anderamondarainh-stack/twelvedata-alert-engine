// Command loadgen floods POST /ingest with NDJSON ticks to rehearse the
// "we push far more data than you'd like" phase.
//
//	go run ./cmd/loadgen -url http://localhost:8080/ingest -rate 50000 -dur 30s
package main

import (
	"bytes"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

func main() {
	target := flag.String("url", "http://localhost:8080/ingest", "ingest endpoint")
	rate := flag.Int("rate", 20000, "ticks per second")
	dur := flag.Duration("dur", 30*time.Second, "duration")
	syms := flag.String("symbols", "AAPL,MSFT,BTC/USD,EUR/USD,ETH/USD", "comma-separated symbols")
	token := flag.String("token", "", "INGEST_TOKEN, if the engine requires one")
	flag.Parse()

	symbols := strings.Split(*syms, ",")
	prices := make([]float64, len(symbols))
	seq := make([]uint64, len(symbols))
	for i := range prices {
		prices[i] = 100
	}
	client := &http.Client{Timeout: 10 * time.Second}
	var sent, failed atomic.Uint64
	perBatch := *rate / 100 // one batch every 10ms
	if perBatch < 1 {
		perBatch = 1
	}
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	tk := time.NewTicker(10 * time.Millisecond)
	defer tk.Stop()
	end := time.Now().Add(*dur)
	start := time.Now()
	for time.Now().Before(end) {
		<-tk.C
		var buf bytes.Buffer
		ts := float64(time.Now().UnixNano()) / 1e9
		for i := 0; i < perBatch; i++ {
			j := rng.Intn(len(symbols))
			prices[j] *= 1 + rng.NormFloat64()*0.0005
			seq[j]++
			fmt.Fprintf(&buf, `{"event":"price","symbol":%q,"price":%.6f,"timestamp":%.6f,"seq":%d}`+"\n",
				symbols[j], prices[j], ts, seq[j])
		}
		req, err := http.NewRequest(http.MethodPost, *target, &buf)
		if err != nil {
			log.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-ndjson")
		if *token != "" {
			req.Header.Set("Authorization", "Bearer "+*token)
		}
		resp, err := client.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			failed.Add(uint64(perBatch))
		} else {
			sent.Add(uint64(perBatch))
		}
		if resp != nil {
			resp.Body.Close()
		}
	}
	el := time.Since(start).Seconds()
	log.Printf("sent=%d failed=%d in %.1fs (%.0f ticks/s)", sent.Load(), failed.Load(), el, float64(sent.Load())/el)
}
