package journal

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAppendSurvivesAbandonAndTornTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "j", "journal.jsonl")
	j, err := Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := j.Append("n", i); err != nil {
			t.Fatal(err)
		}
	}
	j.Abandon() // kill -9: no flush, no close protocol

	// The process died half-way through a fourth record.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"t":"n","d":`); err != nil {
		t.Fatal(err)
	}
	f.Close()

	recs, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 3 {
		t.Fatalf("read %d records, want the 3 complete ones", len(recs))
	}
	for i, r := range recs {
		if r.Kind != "n" || string(r.Data) != string(rune('0'+i)) {
			t.Errorf("record %d = %s %s", i, r.Kind, r.Data)
		}
	}

	// Reopening compacts to what the caller keeps and drops the torn tail.
	j, err = Open(path, recs[1:])
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Append("n", 9); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	recs, err = Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 3 || string(recs[0].Data) != "1" || string(recs[2].Data) != "9" {
		t.Fatalf("after compaction: %+v", recs)
	}
	if err := j.Append("n", 1); err == nil {
		t.Error("append after close must fail, not vanish")
	}
}

func TestReadMissingFileIsEmpty(t *testing.T) {
	recs, err := Read(filepath.Join(t.TempDir(), "nope.jsonl"))
	if err != nil || len(recs) != 0 {
		t.Fatalf("recs=%v err=%v", recs, err)
	}
}
