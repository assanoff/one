// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cluster

import (
	"bytes"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// timeLayout is how rac writes and reads times: local, without a zone.
const timeLayout = "2006-01-02T15:04:05"

// record is one object of rac's output: "name : value" lines.
type record map[string]string

// parse splits rac's output into objects: blocks of "name : value" lines
// with a blank line between them. A value in double quotes is unquoted,
// doubled quotes inside it undoubled. Indented lines (the licenses of
// session list --licenses) belong to the object they are in and are kept
// only when the object has no such name yet.
func parse(out string) []record {
	var recs []record
	cur := record{}
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			if len(cur) > 0 {
				recs = append(recs, cur)
				cur = record{}
			}
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if _, seen := cur[k]; seen && strings.HasPrefix(line, " ") {
			continue
		}
		cur[k] = unquote(strings.TrimSpace(v))
	}
	if len(cur) > 0 {
		recs = append(recs, cur)
	}
	return recs
}

func unquote(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return strings.ReplaceAll(s[1:len(s)-1], `""`, `"`)
	}
	if s == "''" { // data-separation of a base without separation
		return ""
	}
	return s
}

// decode makes rac's output a string: UTF-8 as is, else the OEM code page
// of a Russian Windows console (866), in which rac writes to a pipe there.
func decode(b []byte) string {
	b = bytes.TrimPrefix(b, []byte("\ufeff"))
	if utf8.Valid(b) {
		return string(b)
	}
	s, err := charmap.CodePage866.NewDecoder().Bytes(b)
	if err != nil {
		return string(b)
	}
	return string(s)
}

func (r record) int(k string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(r[k]))
	return n
}

func (r record) int64(k string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(r[k]), 10, 64)
	return n
}

func (r record) float(k string) float64 {
	f, _ := strconv.ParseFloat(strings.TrimSpace(r[k]), 64)
	return f
}

// bool reads yes/no and on/off.
func (r record) bool(k string) bool {
	switch strings.ToLower(r[k]) {
	case "yes", "on", "true", "1":
		return true
	}
	return false
}

func (r record) time(k string) time.Time {
	t, err := time.ParseInLocation(timeLayout, r[k], time.Local)
	if err != nil || t.Year() < 2000 { // 0001-01-01T00:00:00: not set
		return time.Time{}
	}
	return t
}

// any is the first of the names that the object has: 1C writes
// available-perfomance, and may one day fix it.
func (r record) any(names ...string) string {
	for _, k := range names {
		if v, ok := r[k]; ok {
			return v
		}
	}
	return ""
}

func parseSessions(out string) []Session {
	recs := parse(out)
	res := make([]Session, 0, len(recs))
	for _, r := range recs {
		res = append(res, Session{
			ID: r["session"], Number: r.int("session-id"), Infobase: r["infobase"],
			Connection: r["connection"], Process: r["process"],
			User: r["user-name"], App: r["app-id"], Host: r["host"], ClientIP: r["client-ip"],
			Started: r.time("started-at"), LastActive: r.time("last-active-at"),
			Hibernate:     r.bool("hibernate"),
			BlockedByDBMS: r.int("blocked-by-dbms"), BlockedByLS: r.int("blocked-by-ls"),
			DurationCurrent: r.int64("duration-current"), MemoryCurrent: r.int64("memory-current"),
			DBProcInfo: r["db-proc-info"],
		})
	}
	return res
}

func parseConnections(out string) []Connection {
	recs := parse(out)
	res := make([]Connection, 0, len(recs))
	for _, r := range recs {
		res = append(res, Connection{
			ID: r["connection"], Number: r.int("conn-id"), Infobase: r["infobase"],
			Process: r["process"], Host: r["host"], App: r["application"],
			Connected: r.time("connected-at"), Session: r.int("session-number"),
			BlockedByLS: r.int("blocked-by-ls"),
		})
	}
	return res
}

func parseProcesses(out string) []Process {
	recs := parse(out)
	res := make([]Process, 0, len(recs))
	for _, r := range recs {
		perf, _ := strconv.ParseFloat(r.any("available-perfomance", "available-performance"), 64)
		res = append(res, Process{
			ID: r["process"], Host: r["host"], Port: r.int("port"), PID: r.int("pid"),
			Running: r.bool("running"), Use: r["use"], Started: r.time("started-at"),
			Memory: r.int64("memory-size"), Connections: r.int("connections"),
			Performance: perf, AvgCallTime: r.float("avg-call-time"),
			AvgDBCallTime: r.float("avg-db-call-time"),
		})
	}
	return res
}

func parseInfobase(r record) *Infobase {
	return &Infobase{
		ID: r["infobase"], Name: r["name"],
		SessionsDeny: r.bool("sessions-deny"), JobsDeny: r.bool("scheduled-jobs-deny"),
		From: r.time("denied-from"), To: r.time("denied-to"),
		Message: r["denied-message"], Code: r["permission-code"], CodeSet: r["permission-code"] != "",
	}
}
