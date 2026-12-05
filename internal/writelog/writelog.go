// Package writelog appends every write mochicli makes to a local JSON Lines
// file, with the record's state before the write, for manual undo.
package writelog

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// FileName is the log's name inside the state directory.
const FileName = "writes.jsonl"

// Entry is one logged write.
type Entry struct {
	Time    time.Time       `json:"time"`
	Op      string          `json:"op"`
	ID      string          `json:"id,omitempty"`
	Before  json.RawMessage `json:"before,omitempty"`
	Request any             `json:"request,omitempty"`
}

// Append writes one entry to dir/writes.jsonl.
func Append(dir string, e Entry) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, FileName), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	b, err := json.Marshal(e)
	if err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Last returns the newest entry for op and id, if any.
func Last(dir, op, id string) (*Entry, error) {
	f, err := os.Open(filepath.Join(dir, FileName))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var last *Entry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var e Entry
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		if e.Op == op && e.ID == id {
			e := e
			last = &e
		}
	}
	return last, sc.Err()
}
