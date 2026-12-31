// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package trace

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// secret is what must not get through, in every shape one meets it in.
const secret = "S3cr3t"

var shapes = []struct{ name, text, want string }{
	{"a connection string", `Srvr="s";Ref="r";Usr="u";Pwd="S3cr3t";`, `Usr="u";Pwd="***";`},
	{"with a quote in it", `File="C:\b";Pwd="a""S3cr3t;x";`, `File="C:\b";Pwd="***";`},
	{"quoted once more", `cs="File=\"C:\\b\";Pwd=\"S3cr3t\";"`, `Pwd="***";`},
	{"without quotes", `File=C:\b;pwd=S3cr3t;Locale=ru`, `pwd="***";Locale=ru`},
	{"/P", `1cv8.exe DESIGNER /N admin /P S3cr3t /Out x.log`, `/N admin /P *** /Out x.log`},
	{"/P in quotes", `/P "my S3cr3t" /Out x.log`, `/P *** /Out x.log`},
	{"/UC", `/F C:\b /UCS3cr3t /Out x.log`, `/F C:\b /UC*** /Out x.log`},
	{"/UC in quotes", `/F C:\b "/UCmy S3cr3t" /Out x.log`, `/F C:\b /UC*** /Out x.log`},
	{"the header", "Authorization: Bearer S3cr3t\nAccept: */*", "Authorization: ***\nAccept: */*"},
	{"a bearer", `curl -H "x: Bearer S3cr3t" y`, `Bearer ***" y`},
	{"the code of a lock", `повторите: one base lock shop --code S3cr3t --jobs`, `one base lock shop --code *** --jobs`},
	{"the code of a lock, quoted", `one base lock shop --code 'my S3cr3t' -n`, `shop --code *** -n`},
	{"the code of a lock, by =", `one base lock --code=S3cr3t shop`, `one base lock --code=*** shop`},
	{"an agent's key", `key one_k1_S3cr3t-_x is wrong`, `key *** is wrong`},
}

func TestHide(t *testing.T) {
	for _, tc := range shapes {
		if got := Hide(tc.text); strings.Contains(got, secret) || !strings.Contains(got, tc.want) {
			t.Errorf("%s: Hide(%s) = %s, want %s in it", tc.name, tc.text, got, tc.want)
		}
	}
	for _, plain := range []string{
		`git log -1 --format=%h`, `ВЫБРАТЬ Товары.Код КАК Код`, `C:\Program Files\1cv8\bin\1cv8.exe`,
		`https://1c.example.com:3230/v1/ops`, `one base lock с --code`, "нужен --code\nвызов: one", `/Out C:\logs\x.log /DumpCfg x.cf`,
	} {
		if got := Hide(plain); got != plain {
			t.Errorf("Hide(%s) = %s: nothing to hide there", plain, got)
		}
	}
}

func TestHideArgs(t *testing.T) {
	args := []string{"DESIGNER", "/N", "admin", "/P", `my "S3cr3t" word`, "/UCS3cr3t 7", "/Out", "x.log", "--code", `a "S3cr3t`}
	want := []string{"DESIGNER", "/N", "admin", "/P", "***", "/UC***", "/Out", "x.log", "--code", "***"}
	if got := HideArgs(args); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("HideArgs = %q, want %q", got, want)
	}
}

// TestHandlersHide: whatever way a secret comes into a log, it does not come
// out of either handler.
func TestHandlersHide(t *testing.T) {
	var out bytes.Buffer
	for name, h := range map[string]slog.Handler{"text": NewHandler(&out, Level), "lines": NewLines(&out)} {
		for _, tc := range shapes {
			out.Reset()
			log := slog.New(h)
			log.Log(t.Context(), Level, tc.text)
			log.Info("m", "s", tc.text, "err", errors.New(tc.text), slog.Group("g", "s", tc.text))
			log.With("s", tc.text).Info("m")
			log.WithGroup("g").Info("m", "s", tc.text)
			log.Info("m", "args", []string{"/P", secret, "/UC" + secret})
			if got := out.String(); strings.Contains(got, secret) || strings.Count(got, "\n") < 5 {
				t.Errorf("%s, %s:\n%s", name, tc.name, got)
			}
		}
	}
}

// TestLevels: the log of a server leaves the lines of --debug out unless it
// is asked for them.
func TestLevels(t *testing.T) {
	for level, want := range map[slog.Level]bool{slog.LevelDebug: false, Level: true} {
		var out bytes.Buffer
		Log(With(t.Context(), slog.New(NewHandler(&out, level))), "git status")
		if got := strings.Contains(out.String(), "level=DEBUG msg=\"git status\""); got != want {
			t.Errorf("level %d: %q", level, out.String())
		}
	}
	Log(context.Background(), "nobody listens") // must not panic
}

func TestTransport(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	var out bytes.Buffer
	client := &http.Client{Transport: Transport(http.DefaultTransport)}
	get := func() error {
		req, err := http.NewRequestWithContext(With(t.Context(), slog.New(NewLines(&out))), http.MethodGet, srv.URL+"/v1/info", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+secret)
		resp, err := client.Do(req)
		if err == nil {
			err = resp.Body.Close()
		}
		return err
	}
	if err := get(); err != nil {
		t.Fatal(err)
	}
	line := out.String()
	for _, want := range []string{"метод=GET", srv.URL + "/v1/info", "код=418", "заняло="} {
		if !strings.Contains(line, want) {
			t.Errorf("no %q in %s", want, line)
		}
	}
	srv.Close()
	if err := get(); err == nil || !strings.Contains(out.String(), "ошибка=") {
		t.Errorf("a request that failed: %v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), secret) {
		t.Errorf("the key is in the log:\n%s", out.String())
	}
}
