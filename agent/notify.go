// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/assanoff/one/config"
)

// How an operation ended, for those who are told of it: the event of a
// Notice.
const (
	NoticeDone     = "done"
	NoticeFailed   = "failed"
	NoticeCanceled = "canceled"
	NoticeWaiting  = "waiting" // a push is done, and the database waits for F7
	NoticeTest     = "test"    // of no operation: one agent notify test
)

// noticeEvents are the events a recipient may ask for.
var noticeEvents = []string{NoticeDone, NoticeFailed, NoticeCanceled, NoticeWaiting}

// Notice is what a recipient is told of the end of an operation: one of an
// operation. It goes to another's system, so it has no text of an error, no
// log, path or connection string. New fields may come; the meaning of these
// does not change without another Version.
type Notice struct {
	Version   int       `json:"version"`
	Event     string    `json:"event"`
	ID        string    `json:"id"` // of the operation
	Op        string    `json:"op"`
	Base      string    `json:"base"`
	Agent     string    `json:"agent"` // name of agent.yaml
	User      string    `json:"user"`
	ErrorCode string    `json:"error_code"` // of failed: REFUSED, NOT_FOUND...; else ""
	Started   time.Time `json:"started_at"`
	Finished  time.Time `json:"finished_at"`
	Text      string    `json:"text"` // all of it for people
}

// opPhrases are the operations in the text of a notice; %s is the base.
var opPhrases = map[string]string{
	"cfg.dump":                  "Выгрузка .cf из %s",
	"cfg.compare":               "Сравнение конфигураций %s",
	"base.dump":                 "Выгрузка .dt из %s",
	"cluster.session.terminate": "Завершение сеансов в %s",
	"cluster.lock":              "Запрет входа в %s",
	"cluster.unlock":            "Снятие запрета входа в %s",
	"cfg.load":                  "Загрузка .cf в %s",
	"cfg.rollback":              "Возврат конфигурации %s",
	"push":                      "Доставка на %s",
	"enterprise.run":            "Запуск клиента 1С в %s",
	"data.exec":                 "Выполнение кода в %s",
	"data.call":                 "Вызов функции в %s",
}

// newNotice is what to tell of the end of op, on the agent named; nil when
// there is nothing: a preview does no work.
func newNotice(agentName string, op *Op) *Notice {
	if op.Preview || op.Finished == nil {
		return nil
	}
	n := &Notice{
		Version: 1, ID: op.ID, Op: op.Op, Base: op.Base, Agent: agentName, User: op.User,
		ErrorCode: op.Code, Started: op.Started, Finished: *op.Finished,
	}
	how := ""
	switch op.State {
	case StateFailed:
		n.Event, how = NoticeFailed, "не выполнено"
		if op.Code != "" && op.Code != codeOther { // the common one tells nothing
			how += ", " + op.Code
		}
		how += ". Подробно: one job status " + op.ID
	case StateCanceled:
		n.Event, how = NoticeCanceled, "прервано"
	default:
		n.Event, how = NoticeDone, "выполнено"
		if res, ok := op.Result.(*PushResult); ok && res.Pending != nil && !res.Pending.Same {
			n.Event, how = NoticeWaiting, "доставлено в основную конфигурацию, база данных ждет F7 в Конфигураторе"
		}
	}
	n.Text = fmt.Sprintf(opPhrases[op.Op], op.Base) + ": " + how
	return n
}

// The kinds of recipients.
const (
	recipientHTTP     = "http"
	recipientTelegram = "telegram"
)

// DefaultTelegram is where the bots of Telegram are.
const DefaultTelegram = "https://api.telegram.org"

// Recipient is one of notify in agent.yaml: whom to tell of the end of an
// operation, and of which ones.
type Recipient struct {
	Type string `yaml:"type"` // http or telegram

	URL    string `yaml:"url,omitempty"`    // http: an address, or env:NAME, file:PATH with one
	Secret string `yaml:"secret,omitempty"` // http: the key of the signature, env:NAME or file:PATH
	Body   string `yaml:"body,omitempty"`   // http: a template of the body; the JSON of the notice without it

	Token string `yaml:"token,omitempty"` // telegram: of the bot, env:NAME or file:PATH
	Chat  string `yaml:"chat,omitempty"`  // telegram: the number of the chat or @channel
	API   string `yaml:"api,omitempty"`   // telegram: another address of the API of bots

	On    []string `yaml:"on,omitempty"`    // events; without it all, and so are the next two
	Ops   []string `yaml:"ops,omitempty"`   // operations
	Bases []string `yaml:"bases,omitempty"` // names of bases

	Name string             `yaml:"-"`
	body *template.Template // of Body
}

// fill checks the recipient described as name and fills what it leaves out.
// The values that may be a secret are not repeated.
func (r *Recipient) fill(name string, bases map[string]*Base) (wrong []error) {
	r.Name = name
	bad := func(format string, args ...any) {
		wrong = append(wrong, fmt.Errorf("notify %s: %w", name, fmt.Errorf(format, args...)))
	}
	ref := func(key, v string) {
		if v != "" && !config.IsSecretRef(v) {
			bad("%s: только ссылка file:ПУТЬ или env:ИМЯ", key)
		}
	}
	only := func(kind string, keys map[string]string) {
		for _, key := range slices.Sorted(maps.Keys(keys)) {
			if keys[key] != "" && r.Type != kind {
				bad("%s указывают только с type: %s", key, kind)
			}
		}
	}
	switch r.Type {
	case recipientHTTP:
		only(recipientTelegram, map[string]string{"token": r.Token, "chat": r.Chat, "api": r.API})
		if r.URL == "" {
			bad("нужен url, адрес получателя")
		} else if _, err := parseURL(r.URL); err != nil && !config.IsSecretRef(r.URL) {
			bad("url: %v, или ссылка на него: file:ПУТЬ, env:ИМЯ", err)
		}
		ref("secret", r.Secret)
		var err error
		if r.body, err = parseBody(r.Body); err != nil {
			bad("body: %v", err)
		}
	case recipientTelegram:
		only(recipientHTTP, map[string]string{"url": r.URL, "secret": r.Secret, "body": r.Body})
		if r.Token == "" {
			bad("нужен token, токен бота")
		}
		ref("token", r.Token)
		if r.Chat == "" {
			bad("нужен chat, номер чата или @канал")
		}
		r.API = cmp.Or(r.API, DefaultTelegram)
		if _, err := parseURL(r.API); err != nil {
			bad("api: %v", err)
		}
	case "":
		bad("нужен type: %s или %s", recipientHTTP, recipientTelegram)
	default:
		bad("неизвестный type %q (%s, %s)", r.Type, recipientHTTP, recipientTelegram)
	}
	among := func(key, what string, given, known []string) {
		if given != nil && len(given) == 0 {
			bad("%s: пустой список; если подходит все, уберите ключ", key)
		}
		for _, v := range given {
			if !slices.Contains(known, v) {
				bad("%s: %s %q (%s)", key, what, v, cmp.Or(strings.Join(known, ", "), "нет ни одной"))
			}
		}
	}
	among("on", "неизвестное событие", r.On, noticeEvents)
	among("ops", "неизвестная операция", r.Ops, slices.Sorted(maps.Keys(opKinds)))
	among("bases", "неизвестная база", r.Bases, slices.Sorted(maps.Keys(bases)))
	return wrong
}

// wants reports whether the recipient is to be told n.
func (r *Recipient) wants(n *Notice) bool {
	in := func(list []string, v string) bool {
		return len(list) == 0 || slices.Contains(list, v)
	}
	return in(r.On, n.Event) && in(r.Ops, n.Op) && in(r.Bases, n.Base)
}

// parseURL reads an address; its error does not repeat it.
func parseURL(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" {
		return nil, errors.New("нужен адрес с https:// или http://")
	}
	return u, nil
}

// parseBody reads a template of a body and tries it: a field that a notice
// does not have is found now, not at the end of an operation. nil for "".
func parseBody(text string) (*template.Template, error) {
	if text == "" {
		return nil, nil
	}
	t, err := template.New("body").Funcs(template.FuncMap{
		"json": func(v any) (string, error) {
			b, err := json.Marshal(v)
			return string(b), err
		},
	}).Parse(text)
	if err != nil {
		return nil, err
	}
	for _, event := range append([]string{NoticeTest}, noticeEvents...) {
		n := &Notice{
			Version: 1, Event: event, ID: "op_A", Op: "push", Base: "shop", Agent: "srv1", User: "alice",
			ErrorCode: "REFUSED", Started: time.Now(), Finished: time.Now(), Text: "Доставка на shop: выполнено",
		}
		if err := t.Execute(io.Discard, n); err != nil {
			return nil, err
		}
	}
	return t, nil
}

// Recipients are the names of notify, sorted.
func (c *Config) Recipients() []string {
	return slices.Sorted(maps.Keys(c.Notify))
}

// target is a recipient with its secrets read: where a notice goes.
type target struct {
	*Recipient
	url    *url.URL
	secret []byte   // of the signature; nil: there is none
	hidden []string // what no text may have, the longest first
}

// botToken is what a token of Telegram looks like. It becomes a part of the
// address, so nothing else may.
var botToken = regexp.MustCompile(`^\d+:[\w-]+$`)

// target reads the secrets of r. They are read for every notice: a file may
// have changed.
func (c *Config) target(r *Recipient) (*target, error) {
	read := func(key, ref string) (string, error) {
		v, err := c.Secret(ref)
		if err != nil {
			return "", fmt.Errorf("%s: %s", key, strings.TrimPrefix(err.Error(), "пароль: "))
		}
		return v, nil
	}
	t := &target{Recipient: r}
	address := r.URL
	if r.Type == recipientTelegram {
		token, err := read("token", r.Token)
		if err != nil {
			return nil, err
		}
		if !botToken.MatchString(token) {
			return nil, errors.New("token: это не токен бота, нужен вида 123456:ABC-def")
		}
		address = strings.TrimRight(r.API, "/") + "/bot" + token + "/sendMessage"
		_, key, _ := strings.Cut(token, ":")
		t.hidden = []string{token, key}
	}
	if config.IsSecretRef(address) {
		var err error
		if address, err = read("url", address); err != nil {
			return nil, err
		}
	}
	var err error
	if t.url, err = parseURL(address); err != nil {
		return nil, fmt.Errorf("url: %w", err)
	}
	if config.IsSecretRef(r.URL) { // every part of the address is a secret then
		u := t.url
		t.hidden = []string{address, u.Host, u.Hostname(), u.Path, u.EscapedPath(), u.RawQuery}
	}
	if r.Secret != "" {
		key, err := read("secret", r.Secret)
		if err != nil {
			return nil, err
		}
		t.secret = []byte(key)
		t.hidden = append(t.hidden, key)
	}
	t.hidden = slices.DeleteFunc(t.hidden, func(s string) bool {
		return len(s) < 2 // no query, the path "/"
	})
	slices.SortFunc(t.hidden, func(a, b string) int { return len(b) - len(a) })
	return t, nil
}

// hide takes the secrets of the recipient out of a text.
func (t *target) hide(text string) string {
	for _, s := range t.hidden {
		text = strings.ReplaceAll(text, s, "***")
	}
	return text
}

// The headers of a notice sent by HTTP.
const (
	headerID        = "X-One-Id"        // the same at every try
	headerTime      = "X-One-Timestamp" // seconds since 1970, of this try
	headerSignature = "X-One-Signature" // sha256=<HMAC of the time, a dot and the body>
)

// request makes the request that tells n.
func (t *target) request(ctx context.Context, n *Notice, now time.Time) (*http.Request, error) {
	var body []byte
	var err error
	switch {
	case t.Type == recipientTelegram:
		body, err = json.Marshal(map[string]string{"chat_id": t.Chat, "text": n.Text})
	case t.body != nil:
		var out bytes.Buffer
		err = t.body.Execute(&out, n)
		body = out.Bytes()
	default:
		body, err = json.Marshal(n)
	}
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.url.String(), bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("адрес получателя не годится")
	}
	kind := "application/json"
	if !json.Valid(body) {
		kind = "text/plain; charset=utf-8"
	}
	req.Header.Set("Content-Type", kind)
	if t.Type == recipientTelegram {
		return req, nil
	}
	at := strconv.FormatInt(now.Unix(), 10)
	req.Header.Set(headerID, n.ID)
	req.Header.Set(headerTime, at)
	if t.secret != nil {
		mac := hmac.New(sha256.New, t.secret)
		_, _ = mac.Write([]byte(at + "."))
		_, _ = mac.Write(body)
		req.Header.Set(headerSignature, "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	return req, nil
}

// sendError is why a notice was not taken, with no secret in it.
type sendError struct {
	msg   string
	again bool          // another try may do
	after time.Duration // but not sooner: the recipient has asked so
}

func (e *sendError) Error() string {
	if e.after > 0 {
		return fmt.Sprintf("%s, просит подождать %s", e.msg, e.after)
	}
	return e.msg
}

// maxAfter is the longest wait a recipient may ask for.
const maxAfter = 24 * time.Hour

// newSender is the client notices go by. The certificates are always checked,
// a redirect is not followed: it would take the notice to who knows whom.
func newSender() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
			ForceAttemptHTTP2: true, DisableKeepAlives: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// send tells the recipient n, once, within limits.notify-timeout. The error
// is a *sendError.
func (c *Config) send(ctx context.Context, client *http.Client, r *Recipient, n *Notice, version string) (err error) {
	t, err := c.target(r)
	if err != nil {
		return &sendError{msg: err.Error()}
	}
	defer func() {
		if v := recover(); v != nil {
			err = &sendError{msg: t.hide(fmt.Sprintf("сбой при отправке: %v", v))}
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, c.Limits.NotifyTimeout)
	defer cancel()
	req, err := t.request(ctx, n, time.Now())
	if err != nil {
		return &sendError{msg: t.hide(err.Error())}
	}
	req.Header.Set("User-Agent", "one-agent/"+version)
	resp, err := client.Do(req)
	if err != nil {
		if e, ok := errors.AsType[*url.Error](err); ok { // it says the address
			err = e.Err
		}
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			err = fmt.Errorf("получатель не ответил за %s (limits.notify-timeout)", c.Limits.NotifyTimeout)
		case errors.Is(err, context.Canceled):
			err = errors.New("прервано раньше, чем получатель ответил")
		}
		return &sendError{msg: t.hide(err.Error()), again: true}
	}
	defer resp.Body.Close() //nolint:errcheck // read only
	return t.answer(resp)
}

// answer reads whether the recipient has taken the notice. What it says in
// the body is told of Telegram only: another's may repeat the address.
func (t *target) answer(resp *http.Response) error {
	code := resp.StatusCode
	e := &sendError{
		msg:   strings.TrimSpace(fmt.Sprintf("получатель ответил %d %s", code, http.StatusText(code))),
		again: code >= 500 || code == http.StatusRequestTimeout || code == http.StatusTooManyRequests,
	}
	if e.again {
		e.after = retryAfter(resp.Header.Get("Retry-After"), time.Now())
	}
	good := code >= 200 && code < 300
	if t.Type == recipientTelegram {
		var said struct {
			OK          bool   `json:"ok"`
			Description string `json:"description"`
			Parameters  struct {
				RetryAfter int64 `json:"retry_after"`
			} `json:"parameters"`
		}
		err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&said)
		switch {
		case good && !said.OK && said.Description == "":
			e.msg += ", но это не ответ Telegram: проверьте api"
			good = false
		case err == nil && said.Description != "":
			good = good && said.OK
			e.msg += ": " + t.hide(firstLine(said.Description))
		}
		if s := said.Parameters.RetryAfter; e.again && s > 0 {
			e.after = time.Duration(min(s, int64(maxAfter/time.Second))) * time.Second
		}
	}
	switch {
	case good:
		return nil
	case code >= 300 && code < 400:
		e.msg += ": по перенаправлениям one не ходит, укажите конечный адрес"
	}
	return e
}

// retryAfter reads the header of the name: seconds or a date.
func retryAfter(v string, now time.Time) time.Duration {
	d := time.Duration(0)
	if s, err := strconv.ParseInt(v, 10, 64); err == nil {
		d = time.Duration(min(s, int64(maxAfter/time.Second))) * time.Second
	} else if at, err := http.ParseTime(v); err == nil {
		d = at.Sub(now).Round(time.Second)
	}
	return min(max(d, 0), maxAfter)
}

// TestNotify sends the recipient name a notice marked as a test, once, by its
// settings as they are; it takes no running agent.
func (c *Config) TestNotify(ctx context.Context, name, version string) (*Notice, error) {
	r := c.Notify[name]
	if r == nil {
		return nil, config.NotFound("в %s нет получателя %s (notify: %s)", c.Path(ConfigFile), name,
			cmp.Or(strings.Join(c.Recipients(), ", "), "пусто"))
	}
	now := time.Now().Truncate(time.Second)
	n := &Notice{
		Version: 1, Event: NoticeTest, ID: strings.Replace(newOpID(), "op_", "test_", 1), Agent: c.Name,
		Started: now, Finished: now, Text: fmt.Sprintf("Пробное оповещение %s от one на %s", name, c.Name),
	}
	if err := c.send(ctx, newSender(), r, n, version); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("оповещение %s не доставлено: %w", name, err)
	}
	return n, nil
}

// notices tells the recipients of agent.yaml of the operations that end,
// apart from the operations: each recipient has a queue of its own, and one
// that hangs or is not there holds nobody.
type notices struct {
	cfg     *Config
	log     *slog.Logger
	version string
	client  *http.Client
	missed  func(n *Notice, name string) // the recipient name was not told n

	ctx  context.Context // of the requests
	cut  context.CancelFunc
	stop chan struct{} // closed when the agent stops: no more tries

	mu      sync.Mutex
	queues  map[string][]*Notice // by recipient, the one being sent not among them
	busy    map[string]bool      // who has a goroutine that empties its queue
	sending sync.WaitGroup
}

func newNotices(cfg *Config, version string, log *slog.Logger, missed func(*Notice, string)) *notices {
	s := &notices{
		cfg: cfg, log: log, version: version, client: newSender(), missed: missed,
		stop: make(chan struct{}), queues: map[string][]*Notice{}, busy: map[string]bool{},
	}
	s.ctx, s.cut = context.WithCancel(context.Background())
	return s
}

// check tells the log of the recipients whose secrets are not there: the
// environment of a service is not that of who has set it up.
func (s *notices) check() {
	for _, name := range s.cfg.Recipients() {
		if _, err := s.cfg.target(s.cfg.Notify[name]); err != nil {
			s.log.Error("notify", "name", name, "err", err)
		}
	}
}

// put queues n for the recipients that want it, and does not wait.
func (s *notices) put(n *Notice) {
	for _, name := range s.cfg.Recipients() {
		r := s.cfg.Notify[name]
		if !r.wants(n) {
			continue
		}
		s.mu.Lock()
		full := len(s.queues[name]) >= s.cfg.Limits.NotifyQueue
		start := !full && !s.busy[name]
		if !full {
			s.queues[name] = append(s.queues[name], n)
		}
		if start {
			s.busy[name] = true
			s.sending.Go(func() { s.empty(r) })
		}
		s.mu.Unlock()
		if full {
			s.lost(r, n, fmt.Errorf("очередь полна, в ней %d (limits.notify-queue)", s.cfg.Limits.NotifyQueue))
		}
	}
}

// empty sends what is queued for r, in order, until there is no more.
func (s *notices) empty(r *Recipient) {
	for {
		s.mu.Lock()
		queue := s.queues[r.Name]
		if len(queue) == 0 {
			s.busy[r.Name] = false
			s.mu.Unlock()
			return
		}
		n := queue[0]
		s.queues[r.Name] = queue[1:]
		s.mu.Unlock()
		start := time.Now()
		if err := s.deliver(r, n); err != nil {
			s.lost(r, n, err)
			continue
		}
		s.log.Info("notify", "name", r.Name, "id", n.ID, "event", n.Event, "took", time.Since(start).Round(time.Millisecond))
	}
}

func (s *notices) lost(r *Recipient, n *Notice, err error) {
	s.log.Error("notify", "name", r.Name, "id", n.ID, "event", n.Event, "err", err)
	s.missed(n, r.Name)
}

// maxNotifyPause is what the pause between two tries grows to.
const maxNotifyPause = 5 * time.Minute

// deliver sends n to r, again after a pause while that may help; every pause
// is twice as long as the one before.
func (s *notices) deliver(r *Recipient, n *Notice) error {
	pause := s.cfg.Limits.NotifyPause
	for try := 1; ; try++ {
		err := s.cfg.send(s.ctx, s.client, r, n, s.version)
		e, failed := errors.AsType[*sendError](err)
		switch {
		case !failed || !e.again:
			return err
		case try >= s.cfg.Limits.NotifyTries:
			return fmt.Errorf("попыток %d: %w", try, err)
		}
		s.log.Warn("notify", "name", r.Name, "id", n.ID, "try", try, "err", err)
		select {
		case <-time.After(max(pause, e.after)):
			pause = min(2*pause, maxNotifyPause)
		case <-s.stop:
			return fmt.Errorf("агент остановлен, попыток %d: %w", try, err)
		}
	}
}

// close lets the notices begun and queued go, for limits.notify-stop at most
// and without another try, and ends the rest.
func (s *notices) close() {
	close(s.stop)
	done := make(chan struct{})
	go func() {
		s.sending.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(s.cfg.Limits.NotifyStop):
	}
	s.cut()
	<-done
}
