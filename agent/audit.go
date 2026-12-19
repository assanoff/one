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
	file, err := os.Open(a.path)
	if os.IsNotExist(err) {
		return []Record{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close() //nolint:errcheck // read only
	out := []Record{}
	r := bufio.NewReader(file)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			var rec Record
			if json.Unmarshal(line, &rec) == nil && f.match(rec) {
				out = append(out, rec)
				if f.Limit > 0 && len(out) > f.Limit {
					out = out[1:]
				}
			}
		}
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func (f AuditFilter) match(r Record) bool {
	return !r.Time.Before(f.Since) && (f.User == "" || r.User == f.User) && (f.Base == "" || r.Base == f.Base)
}

// LastSeen is the time of each user's last call.
func (a *Audit) LastSeen() (map[string]time.Time, error) {
	recs, err := a.Read(AuditFilter{})
	if err != nil {
		return nil, err
	}
	seen := map[string]time.Time{}
	for _, r := range recs {
		if r.User != "" && r.Time.After(seen[r.User]) {
			seen[r.User] = r.Time
		}
	}
	return seen, nil
}
