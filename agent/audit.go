// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"
	"time"
)

// Record is one line of the audit: who called what, from where, and how
// it ended.
type Record struct {
	Time   time.Time `json:"time"`
	User   string    `json:"user,omitempty"`
	IP     string    `json:"ip"`
	Method string    `json:"method"`
	Path   string    `json:"path"`
	Base   string    `json:"base,omitempty"`
	Op     string    `json:"op,omitempty"`
	Detail string    `json:"detail,omitempty"` // the start of a query's text, an operation's id
	Status int       `json:"status"`
	MS     int64     `json:"ms"`
	Error  string    `json:"error,omitempty"`
}

// Audit is audit.jsonl: one JSON object a line, appended, never rewritten.
type Audit struct {
	path string
	mu   sync.Mutex
}

// OpenAudit opens the audit file; it is made at the first record.
func OpenAudit(path string) *Audit { return &Audit{path: path} }

// Add appends a record.
func (a *Audit) Add(r Record) error {
	line, err := json.Marshal(r)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	f, err := os.OpenFile(a.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(append(line, '\n'))
	return errors.Join(werr, f.Close())
}

// AuditFilter picks records.
type AuditFilter struct {
	Since time.Time
	User  string
	Base  string
	Limit int // the last so many; 0: all
}

// Read returns the records the filter picks, oldest first.
func (a *Audit) Read(f AuditFilter) ([]Record, error) {
	out := []Record{}
	err := a.scan(func(rec Record) {
		if f.match(rec) {
			out = append(out, rec)
			if f.Limit > 0 && len(out) > f.Limit {
				out = out[1:]
			}
		}
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// scan gives f the records, oldest first; there are none without the file.
func (a *Audit) scan(f func(Record)) error {
	file, err := os.Open(a.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close() //nolint:errcheck // read only
	r := bufio.NewReader(file)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			var rec Record
			if json.Unmarshal(line, &rec) == nil {
				f(rec)
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (f AuditFilter) match(r Record) bool {
	return !r.Time.Before(f.Since) && (f.User == "" || r.User == f.User) && (f.Base == "" || r.Base == f.Base)
}

// LastSeen is the time of each user's last call.
func (a *Audit) LastSeen() (map[string]time.Time, error) {
	seen := map[string]time.Time{}
	err := a.scan(func(r Record) {
		if r.User != "" && r.Time.After(seen[r.User]) {
			seen[r.User] = r.Time
		}
	})
	if err != nil {
		return nil, err
	}
	return seen, nil
}
