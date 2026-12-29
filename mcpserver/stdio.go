// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package mcpserver

import (
	"bytes"
	"encoding/json"
	"io"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Stdio is the stdio transport with one change: when the client closes its
// end of the input, the server first answers the requests it has read. The
// SDK ends the session at the end of input at once, so a script that wrote
// its requests and closed the pipe (echo ... | one mcp serve) got no answers.
func Stdio(in io.Reader, out io.Writer) mcp.Transport {
	p := &pending{}
	p.cond = sync.NewCond(&p.mu)
	return &mcp.IOTransport{
		Reader: &drainReader{r: in, p: p},
		Writer: &answerWriter{w: out, p: p},
	}
}

// pending counts the requests read and not answered yet.
type pending struct {
	mu   sync.Mutex
	cond *sync.Cond
	n    int
}

func (p *pending) add(k int) {
	if k == 0 {
		return
	}
	p.mu.Lock()
	p.n += k
	p.mu.Unlock()
	p.cond.Broadcast()
}

// wait returns when every request read has its answer.
func (p *pending) wait() {
	p.mu.Lock()
	for p.n > 0 {
		p.cond.Wait()
	}
	p.mu.Unlock()
}

// drainReader counts the requests in the lines it reads, and holds the end
// of input back until they are answered. Data that comes with the end is
// handed over first: the decoder asks for more only after it has passed on
// every message it got, so by the next call those are being handled.
type drainReader struct {
	r    io.Reader
	p    *pending
	line []byte // the start of a line not read to its end
}

func (d *drainReader) Read(b []byte) (int, error) {
	n, err := d.r.Read(b)
	d.count(b[:n])
	if err == io.EOF {
		if n > 0 {
			return n, nil
		}
		d.p.wait()
	}
	return n, err
}

func (d *drainReader) count(chunk []byte) {
	for len(chunk) > 0 {
		i := bytes.IndexByte(chunk, '\n')
		if i < 0 {
			d.line = append(d.line, chunk...)
			return
		}
		line := chunk[:i]
		if len(d.line) > 0 {
			line = append(d.line, line...)
			d.line = d.line[:0]
		}
		d.p.add(messages(line, true))
		chunk = chunk[i+1:]
	}
}

func (d *drainReader) Close() error { return nil }

// answerWriter takes the answers off the count as they are written: the
// SDK writes one message, or one batch, a call.
type answerWriter struct {
	w io.Writer
	p *pending
}

func (a *answerWriter) Write(b []byte) (int, error) {
	n, err := a.w.Write(b)
	a.p.add(-messages(b, false))
	return n, err
}

func (a *answerWriter) Close() error { return nil }

// messages counts the requests (requests true) or the answers in one line
// of JSON-RPC: a message or a batch. A request has a method and an id, an
// answer an id and no method; notifications have no id.
func messages(line []byte, requests bool) int {
	line = bytes.TrimSpace(line)
	var batch []json.RawMessage
	if len(line) > 0 && line[0] == '[' {
		if json.Unmarshal(line, &batch) != nil {
			return 0
		}
	} else {
		batch = []json.RawMessage{line}
	}
	k := 0
	for _, m := range batch {
		var probe struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(m, &probe) != nil || len(probe.ID) == 0 || string(probe.ID) == "null" {
			continue
		}
		if (probe.Method != "") == requests {
			k++
		}
	}
	return k
}
