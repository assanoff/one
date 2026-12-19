// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/assanoff/one/cluster"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/data"
	"github.com/assanoff/one/mcpserver"
)

// Client is one on your machine talking to an agent: its certificate
// pinned by the fingerprint trust wrote, the key in every request.
type Client struct {
	name, url, key string
	http           *http.Client
}

// NewClient makes a client of the agent name at url.
func NewClient(name, url, fingerprint, key string) *Client {
	return &Client{
		name: name, url: url, key: key,
		http: &http.Client{Transport: &http.Transport{
			TLSClientConfig:       PinnedTLS(fingerprint),
			ResponseHeaderTimeout: 3 * time.Minute,  // a query waits its turn, then runs
			ExpectContinueTimeout: 10 * time.Second, // an upload waits for the agent's yes
		}},
	}
}

// request sends a request and checks the answer: an error of the agent
// comes back as the error of the same kind here, with the same exit code.
func (c *Client) request(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.url+path, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.send(req)
}

// send sends a request with the key and turns an error answer into the
// error of the same kind.
func (c *Client) send(req *http.Request) (*http.Response, error) {
	req.Header.Set("Authorization", "Bearer "+c.key)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("агент %s: %w", c.name, err)
	}
	if resp.StatusCode < 300 {
		return resp, nil
	}
	defer resp.Body.Close() //nolint:errcheck // read only
	var e ErrorBody
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&e) != nil || e.Error.Message == "" {
		return nil, fmt.Errorf("агент %s: %s", c.name, resp.Status)
	}
	return nil, codeError(e.Error.Code, "агент "+c.name+": "+e.Error.Message)
}

// codeError is an error of the kind an error code of the agent says, for
// the exit code: NOT_FOUND 4, a refusal 5, USAGE 2, the rest 1.
func codeError(code, msg string) error {
	switch code {
	case "NOT_FOUND":
		return config.NotFound("%s", msg)
	case "FORBIDDEN", "UNAUTHENTICATED", "REFUSED", "RATE_LIMITED":
		return config.Refused("%s", msg)
	case "USAGE":
		return usageError(msg)
	}
	return errors.New(msg)
}

// Failure is how an operation that is not done ended, as an error of the
// kind its code says, after prefix; nil when it is done.
func (op *Op) Failure(prefix string) error {
	if op.State == StateDone {
		return nil
	}
	msg := op.State
	if op.Error != nil {
		msg = *op.Error
	}
	return codeError(op.Code, prefix+": "+msg)
}

// usageError is the agent's answer USAGE: the request was wrong, as a
// mistake in a command's arguments is (exit code 2).
type usageError string

func (e usageError) Error() string { return string(e) }

// Usage marks the error for the exit code.
func (usageError) Usage() bool { return true }

// call sends a request and decodes the JSON answer into out.
func (c *Client) call(ctx context.Context, method, path string, body, out any) error {
	resp, err := c.request(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close() //nolint:errcheck // read only
	dec := json.NewDecoder(resp.Body)
	dec.UseNumber()
	return dec.Decode(out)
}

// Info is the agent's own information, with the key's user and rights.
func (c *Client) Info(ctx context.Context) (*Info, error) {
	var out Info
	return &out, c.call(ctx, http.MethodGet, "/v1/info", nil, &out)
}

// Bases lists the bases the key may reach.
func (c *Client) Bases(ctx context.Context) ([]BaseInfo, error) {
	var out []BaseInfo
	return out, c.call(ctx, http.MethodGet, "/v1/bases", nil, &out)
}

// Base is one base of the agent, read as a local one is: what query,
// metadata, describe and mcp serve need.
func (c *Client) Base(name string) *RemoteBase {
	return &RemoteBase{c: c, name: name}
}

// RemoteBase is a base read through its agent. It writes nothing.
type RemoteBase struct {
	c    *Client
	name string
}

func (b *RemoteBase) path(what string) string {
	return "/v1/data/" + url.PathEscape(b.name) + "/" + what
}

// Info is the base's configuration and versions.
func (b *RemoteBase) Info(ctx context.Context) (*data.Info, error) {
	var out data.Info
	return &out, b.c.call(ctx, http.MethodGet, b.path("info"), nil, &out)
}

// Query runs a query as the agent's read user.
func (b *RemoteBase) Query(ctx context.Context, in data.QueryRequest) (*data.QueryResult, error) {
	var out QueryResult
	out.QueryResult = &data.QueryResult{}
	if err := b.c.call(ctx, http.MethodPost, b.path("query"), in, &out); err != nil {
		return nil, err
	}
	for _, row := range out.Rows {
		for k, v := range row {
			row[k] = asRef(v)
		}
	}
	return out.QueryResult, nil
}

// asRef turns a reference back from its JSON, {type, id, text}, so that it
// prints as a local one does: by its presentation.
func asRef(v any) any {
	m, ok := v.(map[string]any)
	if !ok || len(m) != 3 {
		return v
	}
	t, ok1 := m["type"].(string)
	id, ok2 := m["id"].(string)
	text, ok3 := m["text"].(string)
	if !ok1 || !ok2 || !ok3 {
		return v
	}
	return data.Ref{Type: t, ID: id, Text: text}
}

// Metadata lists the objects of a kind.
func (b *RemoteBase) Metadata(ctx context.Context, kind, contains string) ([]data.MetaItem, error) {
	q := url.Values{"kind": {kind}}
	if contains != "" {
		q.Set("contains", contains)
	}
	var out mcpserver.MetadataResult
	return out.Items, b.c.call(ctx, http.MethodGet, b.path("metadata")+"?"+q.Encode(), nil, &out)
}

// Describe shows one object's attributes and tables.
func (b *RemoteBase) Describe(ctx context.Context, name string) (*data.MetaObject, error) {
	var out data.MetaObject
	q := url.Values{"name": {name}}
	return &out, b.c.call(ctx, http.MethodGet, b.path("describe")+"?"+q.Encode(), nil, &out)
}

// Write is refused: through the agent one only reads.
func (b *RemoteBase) Write(context.Context, data.WriteRequest) (*data.WriteResult, error) {
	return nil, config.Refused("база %s — через агента %s: только чтение", b.name, b.c.name)
}

// Sessions are the cluster's sessions in base; in every server base of the
// key when base is "".
func (c *Client) Sessions(ctx context.Context, base, app string, blocking bool) ([]cluster.Session, error) {
	q := url.Values{}
	if base != "" {
		q.Set("base", base)
	}
	if app != "" {
		q.Set("app", app)
	}
	if blocking {
		q.Set("blocking", "true")
	}
	var out struct {
		Sessions []cluster.Session `json:"sessions"`
	}
	return out.Sessions, c.call(ctx, http.MethodGet, "/v1/cluster/sessions?"+q.Encode(), nil, &out)
}

// LockState is whether sessions and scheduled jobs may enter base.
func (c *Client) LockState(ctx context.Context, base string) (*cluster.Infobase, error) {
	var out cluster.Infobase
	return &out, c.call(ctx, http.MethodGet, "/v1/cluster/lock?base="+url.QueryEscape(base), nil, &out)
}

// Start starts an operation.
func (c *Client) Start(ctx context.Context, req OpRequest) (*Op, error) {
	var out Op
	return &out, c.call(ctx, http.MethodPost, "/v1/ops", req, &out)
}

// Op is an operation's state.
func (c *Client) Op(ctx context.Context, id string) (*Op, error) {
	var out Op
	return &out, c.call(ctx, http.MethodGet, "/v1/ops/"+url.PathEscape(id), nil, &out)
}

// Cancel cancels an operation that runs.
func (c *Client) Cancel(ctx context.Context, id string) error {
	resp, err := c.request(ctx, http.MethodDelete, "/v1/ops/"+url.PathEscape(id), nil)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// Follow copies an operation's log to w as it grows and returns the
// operation once it has ended.
func (c *Client) Follow(ctx context.Context, id string, w io.Writer) (*Op, error) {
	resp, err := c.request(ctx, http.MethodGet, "/v1/ops/"+url.PathEscape(id)+"/log", nil)
	if err != nil {
		return nil, err
	}
	_, err = io.Copy(w, resp.Body)
	err = errors.Join(err, resp.Body.Close())
	if err != nil {
		return nil, err
	}
	return c.Op(ctx, id)
}

// Upload sends the local file path to the agent's files under name: the
// .cf a push or cfg.load takes. Its SHA-256 goes along, so a file broken on
// the way is refused.
func (c *Client) Upload(ctx context.Context, path, name string) (*Upload, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck // read only
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.url+"/v1/files/"+url.PathEscape(name), f)
	if err != nil {
		return nil, err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Content-SHA256", hex.EncodeToString(h.Sum(nil)))
	req.Header.Set("Expect", "100-continue") // a refusal comes before the body is sent
	resp, err := c.send(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close() //nolint:errcheck // read only
	var out Upload
	return &out, json.NewDecoder(resp.Body).Decode(&out)
}

// Delete removes a file of the agent's.
func (c *Client) Delete(ctx context.Context, name string) error {
	resp, err := c.request(ctx, http.MethodDelete, "/v1/files/"+url.PathEscape(name), nil)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// Download saves a result file of the agent as dst: into a part file
// first, renamed when whole.
func (c *Client) Download(ctx context.Context, name, dst string) (err error) {
	resp, err := c.request(ctx, http.MethodGet, "/v1/files/"+url.PathEscape(name), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close() //nolint:errcheck // read only
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	part := dst + ".part"
	f, err := os.Create(part)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(part)
		}
	}()
	_, err = io.Copy(f, resp.Body)
	if err = errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("агент %s: файл %s: %w", c.name, name, err)
	}
	return os.Rename(part, dst)
}
