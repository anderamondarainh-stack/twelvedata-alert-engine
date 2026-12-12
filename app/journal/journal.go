// Package journal is the engine's only durable state: an append-only file of
// JSON lines. Every change that must survive `kill -9` (rules, alerts, rule
// state, eval ticks) is one line, written with a single write(2) before the
// change is acknowledged. A process kill cannot lose a completed write; fsync
// runs in the background to also bound the loss on a power cut.
//
// On start the file is read back in order; a torn last line (the process died
// mid-write) is cut off. The journal does not know what the records mean:
// domains register for the kinds they own.
package journal

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

// Record is one journal line.
type Record struct {
	Kind string          `json:"t"`
	Data json.RawMessage `json:"d"`
}

// Journal is safe for concurrent use.
type Journal struct {
	path  string
	mu    sync.Mutex
	f     *os.File
	dirty bool
	size  atomic.Int64
	stop  chan struct{}
	done  chan struct{}
}

// Read loads every intact record of the file at path, oldest first. A missing
// file is an empty journal. Lines that do not parse are skipped: the last one
// is the signature of a kill mid-write, anything else is logged.
func Read(path string) ([]Record, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var recs []Record
	r := bufio.NewReaderSize(f, 1<<20)
	for line := 1; ; line++ {
		b, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(b)) > 0 {
			var rec Record
			complete := err == nil
			if jerr := json.Unmarshal(b, &rec); jerr != nil || rec.Kind == "" || !complete {
				if complete {
					slog.Warn("journal: skipping unreadable line", "line", line)
				} else {
					slog.Warn("journal: dropping torn last line", "line", line)
				}
			} else {
				recs = append(recs, rec)
			}
		}
		if err == io.EOF {
			return recs, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// Open rewrites the file with exactly the given records (the compacted
// history the caller decided to keep) and opens it for appending. The rewrite
// goes through a temporary file and an atomic rename, so a kill at any point
// leaves either the old file or the new one.
func Open(path string, keep []Record) (*Journal, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	tmp := path + ".tmp"
	tf, err := os.Create(tmp)
	if err != nil {
		return nil, err
	}
	w := bufio.NewWriterSize(tf, 1<<20)
	enc := json.NewEncoder(w)
	for i := range keep {
		if err := enc.Encode(&keep[i]); err != nil {
			tf.Close()
			return nil, err
		}
	}
	if err := errors.Join(w.Flush(), tf.Sync(), tf.Close()); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	j := &Journal{path: path, f: f, stop: make(chan struct{}), done: make(chan struct{})}
	if st, err := f.Stat(); err == nil {
		j.size.Store(st.Size())
	}
	go j.syncLoop()
	return j, nil
}

// Append writes one record. When it returns nil the record survives a kill
// of the process.
func (j *Journal) Append(kind string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("journal: encode %s: %w", kind, err)
	}
	line, err := json.Marshal(Record{Kind: kind, Data: data})
	if err != nil {
		return fmt.Errorf("journal: encode %s: %w", kind, err)
	}
	line = append(line, '\n')
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.f == nil {
		return errors.New("journal: closed")
	}
	n, err := j.f.Write(line)
	j.dirty = true
	if err != nil {
		// A partial line would swallow the next record: cut it off.
		if n > 0 {
			if terr := j.f.Truncate(j.size.Load()); terr != nil {
				j.size.Add(int64(n))
			}
		}
		return fmt.Errorf("journal: write %s: %w", kind, err)
	}
	j.size.Add(int64(n))
	return nil
}

// Size is the journal size in bytes.
func (j *Journal) Size() int64 { return j.size.Load() }

func (j *Journal) syncLoop() {
	defer close(j.done)
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-j.stop:
			return
		case <-t.C:
			j.mu.Lock()
			if j.dirty && j.f != nil {
				if err := j.f.Sync(); err != nil {
					slog.Error("journal: fsync", "err", err)
				}
				j.dirty = false
			}
			j.mu.Unlock()
		}
	}
}

// Close flushes and closes the file.
func (j *Journal) Close() error {
	close(j.stop)
	<-j.done
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.f == nil {
		return nil
	}
	err := errors.Join(j.f.Sync(), j.f.Close())
	j.f = nil
	return err
}

// Abandon closes the file handle without flushing anything extra. Tests and
// the chaos lab use it to stand in for `kill -9`: whatever was appended is on
// disk, nothing else happens.
func (j *Journal) Abandon() {
	close(j.stop)
	<-j.done
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.f != nil {
		j.f.Close()
		j.f = nil
	}
}
