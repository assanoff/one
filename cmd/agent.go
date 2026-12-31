// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/fileflow"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/trace"
)

func newAgentCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "agent",
		Short: "Агент на сервере 1С",
		Long: `Агент на сервере 1С делает то, чего one с вашей машины не может: читает серверные базы, доставляет
.cf, снимает .dt, управляет сеансами. Доступ по HTTPS с ключом. Все команды выполняют на сервере,
только connect на машине разработчика.`,
	}
	group(c, "first", "Начало:", newAgentInitCmd(a), newAgentBaseCmd(a), newAgentKeyCmd(a), newAgentServeCmd(a), newAgentConnectCmd(a))
	group(c, "later", "Потом:", newAgentStatusCmd(a), newAgentConfigCmd(a), newAgentPasswdCmd(a), newAgentNotifyCmd(a),
		newAgentInstallCmd(a), newAgentUninstallCmd(a))
	return c
}

// agentHome is the agent's folder unless a flag names another.
func agentHome() string {
	return cmp.Or(os.Getenv("ONE_AGENT_DIR"), agent.DefaultDir())
}

// agentDir adds --agent-dir, the agent's folder; the global -C/--dir is
// another thing, the folder one works in.
func agentDir(c *cobra.Command, dir *string) {
	c.Flags().StringVar(dir, "agent-dir", agentHome(), "каталог: агента, иначе $ONE_AGENT_DIR или "+agent.DefaultDir())
	c.PreRunE = func(*cobra.Command, []string) error {
		var err error
		*dir, err = filepath.Abs(*dir)
		return err
	}
}

func newAgentInitCmd(a *app) *cobra.Command {
	var dir, listen string
	var hosts, nets []string
	var open bool
	c := &cobra.Command{
		Use:   "init",
		Short: "Настройка и первый запуск агента",
		Long: `Создает каталог агента: agent.yaml, secrets.yaml, сертификат HTTPS. Потом по вопросам ведет до
работающего агента: мастер-пароль, сети, базы, первый ключ, запуск. Ctrl+C прекращает вопросы,
записанное остается, а следующая команда печатается.

Без вопросов: мастер-пароль в ONE_AGENT_PASSWORD или --no-encryption, и --allow-from.`,
		Example: `  one agent init --host 1c.example.com
  one agent init --host 1c.example.com --allow-from 192.0.2.0/24 --no-encryption`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			for _, f := range []string{agent.ConfigFile, agent.CertFile} {
				if fileflow.Exists(filepath.Join(dir, filepath.FromSlash(f))) {
					return config.Refused("агент в %s уже настроен (%s): меняйте его командами one agent config; "+
						"отпечаток покажет one agent status", dir, f)
				}
			}
			if err := errors.Join(agent.CheckListen(listen), checkNets(nets)); err != nil {
				return usageError{err}
			}
			if a.preview {
				say(a, c, "создать %s: agent.yaml, secrets.yaml, сертификат", a.short(dir))
				return nil
			}
			ask, password, keep := person(c), "", false
			// A call that has it all is a script's, be it run at a terminal.
			told := (open || os.Getenv(agent.PasswordEnv) != "") && c.Flags().Changed("allow-from")
			if !open {
				var err error
				if password, keep, err = initPassword(ask); err != nil {
					return err
				}
			}
			if ask != nil && !c.Flags().Changed("allow-from") {
				_, err := ask.until("кому можно подключаться, сети через запятую [только эта машина]", "", func(answer string) error {
					nets = commaList(answer)
					return checkNets(nets)
				})
				if err != nil {
					return err
				}
			}
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return err
			}
			if err := agent.Protect(dir); err != nil {
				return err
			}
			fp, err := agent.OpenSecrets(dir).Renew(c.Context(), password, keep, hosts)
			if err != nil {
				return err
			}
			from := make([]string, 0, len(nets)+2)
			for _, n := range append([]string{"127.0.0.1/32", "::1/128"}, nets...) {
				from = append(from, strconv.Quote(n))
			}
			text := fmt.Sprintf(agent.ConfigTemplate, listen, strings.Join(from, ", "))
			if err := fileflow.ReplaceBytes(filepath.Join(dir, agent.ConfigFile), []byte(text), 0o600); err != nil {
				return err
			}
			say(a, c, "агент настроен: %s", a.short(filepath.Join(dir, agent.ConfigFile)))
			if ask == nil || a.json || told {
				say(a, c, "дальше: %s", agentLine(c, dir, "base add"))
				return a.printFingerprint(c, dir, fp)
			}
			if err := a.printFingerprint(c, dir, fp); err != nil {
				return err
			}
			return a.setUp(c, ask, dir, password)
		},
	}
	agentDir(c, &dir)
	f := c.Flags()
	f.StringVar(&listen, "listen", agent.DefaultListen, "адрес: и порт агента, по умолчанию "+agent.DefaultListen)
	f.StringSliceVar(&hosts, "host", nil, "имена: и адреса сервера для сертификата, через запятую")
	f.StringSliceVar(&nets, "allow-from", nil, "сети: с которых можно к агенту, кроме этой машины, через запятую")
	f.BoolVar(&open, "no-encryption", false, "без мастер-пароля, секреты лежат открытым текстом")
	return c
}

// commaList are the words of a list a person types, with commas or spaces.
func commaList(answer string) []string {
	return strings.Fields(strings.ReplaceAll(answer, ",", " "))
}

// checkNets says which of the networks for allow-from is not one.
func checkNets(nets []string) error {
	for _, n := range nets {
		if _, err := agent.ParseNet(n); err != nil {
			return err
		}
	}
	return nil
}

func newAgentServeCmd(a *app) *cobra.Command {
	var dir, listen string
	c := &cobra.Command{
		Use:   "serve",
		Short: "Запуск агента в текущем окне",
		Long: `Запускает агента в этом окне: адрес, отпечаток сертификата, базы, потом строка на каждый вызов.
Ctrl+C останавливает его: идущей операции он дожидается, второй Ctrl+C прерывает и ее. Подробный лог
в agent.log каталога агента.`,
		Example: `  one agent serve
  one agent serve --agent-dir D:\one-agent --listen 127.0.0.1:3230`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			serve := func(ctx context.Context, log *slog.Logger, ready func(string)) error {
				cfg, err := agent.LoadConfig(dir)
				if err != nil {
					return err
				}
				if err := cfg.Secrets.Unlock(nil); err != nil {
					return err
				}
				if listen != "" {
					cfg.Listen = listen
				}
				srv := agent.New(cfg, version(), log)
				srv.Ready = ready
				return srv.Run(ctx)
			}
			service, err := agent.RunAsService(func(ctx context.Context, ready func(string)) error {
				f, err := os.OpenFile(filepath.Join(dir, "agent.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
				if err != nil {
					return err // the journal of Windows has it
				}
				defer f.Close() //nolint:errcheck // a log
				err = serve(ctx, slog.New(trace.NewHandler(f, a.logLevel())), ready)
				if err != nil {
					_, _ = fmt.Fprintf(f, "one agent: %v\n", err)
				}
				return err
			})
			if service {
				return err
			}
			return a.serveWindow(c, person(c), dir, listen)
		},
	}
	agentDir(c, &dir)
	c.Flags().StringVar(&listen, "listen", "", "адрес: и порт вместо listen из agent.yaml")
	return c
}

// serveWindow runs the agent in a terminal: where it answers and for which
// bases, then a line for every call. Its log goes to agent.log, as the
// service's does; the window has the errors of it, with -v all. ask is asked
// for the master password.
func (a *app) serveWindow(c *cobra.Command, ask asker, dir, listen string) error {
	cfg, err := agent.LoadConfig(dir)
	if err != nil {
		return err
	}
	if err := cfg.Secrets.Unlock(ask); err != nil {
		return err
	}
	cfg.Listen = cmp.Or(listen, cfg.Listen)
	f, err := os.OpenFile(cfg.Path("agent.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close() //nolint:errcheck // a log
	level := slog.LevelError
	if a.verbose {
		level = slog.LevelDebug
	}
	w := &window{out: a.progress(c)}
	inWindow := trace.NewHandler(w, level)
	if a.debug {
		inWindow = a.log.Handler()
	}
	srv := agent.New(cfg, version(), slog.New(slog.NewMultiHandler(trace.NewHandler(f, a.logLevel()), inWindow)))
	srv.Ready = func(addr string) { w.ready(cfg, addr) }
	srv.Heard = w.heard
	srv.Stopping = w.stopping
	if err := srv.Run(c.Context()); err != nil {
		return err
	}
	if len(w.cut) > 0 {
		return fmt.Errorf("агент остановлен, прервано: %s: %w", strings.Join(w.cut, ", "), context.Canceled)
	}
	say(a, c, "агент остановлен")
	return nil
}

// logLevel is the level of agent.log: with --debug every call is there.
func (a *app) logLevel() slog.Level {
	if a.debug {
		return trace.Level
	}
	return slog.LevelInfo
}

// window is the terminal one agent serve runs in; lines come from many
// goroutines.
type window struct {
	out io.Writer

	mu   sync.Mutex
	stop bool     // the agent stops
	cut  []string // the operations it cut short by that
}

func (w *window) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.out.Write(p)
}

func (w *window) heard(e agent.Event) {
	w.mu.Lock()
	if w.stop && e.State == agent.StateCanceled {
		w.cut = append(w.cut, e.What+" "+e.Base)
	}
	w.mu.Unlock()
	_, _ = io.WriteString(w, eventLine(e))
}

func (w *window) ready(cfg *agent.Config, addr string) {
	fp, err := agent.CertFingerprint(cfg.Path(agent.CertFile))
	if err != nil {
		fp = err.Error()
	}
	bases := make([]string, 0, len(cfg.Bases))
	for _, n := range cfg.Names() {
		if cfg.Bases[n].Role == config.RoleProd {
			n += " (рабочая)"
		}
		bases = append(bases, n)
	}
	if len(bases) == 0 {
		bases = []string{"нет, добавьте: one agent base add"}
	}
	_, _ = fmt.Fprintf(w, "one agent %s\nадрес      %s\nотпечаток  %s\nкаталог    %s\nбазы       %s\n"+
		"остановить: Ctrl+C\n\n", version(), windowAddr(cfg, addr), fp, cfg.Dir, strings.Join(bases, ", "))
}

// calledBy splits the address an agent listens on. When that is every address
// of the machine, the host is the first name given to init --host, "" for
// none.
func calledBy(cfg *agent.Config, listen string) (host, port string, every bool) {
	host, port, _ = net.SplitHostPort(listen)
	ip, err := netip.ParseAddr(host)
	if every = host == "" || err == nil && ip.IsUnspecified(); every {
		host = ""
		if hosts := agent.CertHosts(cfg.Path(agent.CertFile)); len(hosts) > 0 {
			host = hosts[0]
		}
	}
	return host, port, every
}

// windowAddr is the address of the agent for those who call it.
func windowAddr(cfg *agent.Config, addr string) string {
	host, port, every := calledBy(cfg, addr)
	if !every {
		return "https://" + addr
	}
	name, _ := os.Hostname()
	return "https://" + net.JoinHostPort(cmp.Or(host, name, "localhost"), port) + " (на всех адресах сервера)"
}

// agentLine is a command of the agent in dir, to be copied.
func agentLine(c *cobra.Command, dir, words string) string {
	words = "one agent " + words
	if c.Flags().Changed("agent-dir") {
		words += ` --agent-dir "` + dir + `"`
	}
	return words
}

// next names the command that comes after this one on an agent that does not
// run yet.
func (a *app) next(c *cobra.Command, cfg *agent.Config) {
	users, _ := agent.OpenUsers(cfg.Path(agent.UsersFile)).List()
	active := func(u *agent.User) bool { return u.Active(time.Now()) }
	words := "serve"
	switch _, runs := probe(c.Context(), cfg); {
	case runs:
		return
	case len(cfg.Names()) == 0:
		words = "base add"
	case !slices.ContainsFunc(users, active):
		words = "key add ИМЯ --scope read,act --bases '*'"
	}
	say(a, c, "дальше: %s", agentLine(c, cfg.Dir, words))
}

// eventLine is a call as the window shows it.
func eventLine(e agent.Event) string {
	took := ""
	if e.Took > 0 {
		unit := time.Millisecond
		if e.Took > time.Second {
			unit = 100 * time.Millisecond
		}
		took = "  " + e.Took.Round(unit).String()
	}
	return fmt.Sprintf("%s  %-10s  %-26s  %-12s  %s%s\n", e.Time.Format(time.TimeOnly),
		cmp.Or(e.User, "-"), e.What, cmp.Or(e.Base, "-"), e.Outcome, took)
}

// stopping says what the agent waits for, and stops waiting at the second
// Ctrl+C. A window closed is not waited in: Windows ends the program in
// seconds, and the operation has to be cut by then.
func (w *window) stopping(ctx context.Context, under []agent.Op) <-chan struct{} {
	w.mu.Lock()
	w.stop = true
	w.mu.Unlock()
	names := make([]string, len(under))
	for i, op := range under {
		names[i] = op.Op + " " + op.Base
	}
	list := strings.Join(names, ", ")
	now := make(chan struct{})
	if !strings.HasPrefix(context.Cause(ctx).Error(), os.Interrupt.String()) {
		_, _ = fmt.Fprintf(w, "останавливаюсь, прерываю: %s\n", list)
		close(now)
		return now
	}
	_, _ = fmt.Fprintf(w, "останавливаюсь, жду конца: %s. Прервать: Ctrl+C еще раз\n", list)
	again := make(chan os.Signal, 1)
	signal.Notify(again, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-again
		_, _ = io.WriteString(w, "больше не жду\n")
		close(now)
	}()
	return now
}

func newAgentInstallCmd(a *app) *cobra.Command {
	var dir, account string
	c := &cobra.Command{
		Use:   "install",
		Short: "Установка службы Windows one-agent",
		Long: `Ставит службу one-agent: запуск вместе с Windows, перезапуск после сбоя. Запускает ее и ждет до
30 с, пока она не ответит. Нужен PowerShell от имени администратора.

Если мастер-пароль спрашивается при запуске, службе ответить некому: сначала one agent passwd.`,
		Example: `  one agent install
  one agent install --account "NT AUTHORITY\NetworkService"`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			cfg, err := agent.LoadConfig(dir)
			if err != nil {
				return err
			}
			mode, err := cfg.Secrets.Mode()
			if err != nil {
				return err
			}
			if mode == agent.ModeAsk {
				return config.Refused("мастер-пароль спрашивается при запуске, а службе ответить некому: " +
					"оставьте его на диске, one agent passwd, на вопрос о запуске ответьте N")
			}
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			if a.preview {
				say(a, c, "служба %s: %s %s", agent.ServiceName, exe, strings.Join(agent.ServeArgs(dir), " "))
				return nil
			}
			if err := agent.Install(exe, dir, account); err != nil {
				return err
			}
			say(a, c, "служба %s установлена и запущена", agent.ServiceName)
			say(a, c, "дальше: %s", agentLine(c, dir, "status"))
			return nil
		},
	}
	agentDir(c, &dir)
	c.Flags().StringVar(&account, "account", "", "запись: учетная, службы, по умолчанию LocalSystem")
	return c
}

func newAgentUninstallCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "uninstall",
		Short: "Удаление службы Windows one-agent",
		Long: `Останавливает и удаляет службу one-agent. Каталог агента остается. Нужен PowerShell от имени
администратора.`,
		Example: `  one agent uninstall
  one agent uninstall -n    что будет сделано`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			if a.preview {
				say(a, c, "остановить и удалить службу %s", agent.ServiceName)
				return nil
			}
			if err := agent.Uninstall(); err != nil {
				return err
			}
			say(a, c, "служба %s удалена; каталог агента не тронут", agent.ServiceName)
			return nil
		},
	}
}

// agentStatus is what status shows.
type agentStatus struct {
	Dir         string            `json:"dir"`
	Listen      string            `json:"listen"`
	Fingerprint string            `json:"fingerprint"`
	Bases       []string          `json:"bases"`
	Secrets     agent.Mode        `json:"secrets"` // open, disk or ask
	Users       int               `json:"users"`
	Files       agent.Files       `json:"files"`      // what files\ takes
	KeepFiles   string            `json:"keep_files"` // limits.keep-files; 0s: for good
	Service     string            `json:"service"`
	Answers     string            `json:"answers"` // what /healthz said
	Running     bool              `json:"running"`
	State       *agent.AgentState `json:"state,omitempty"`
	Errors      map[string]string `json:"errors,omitempty"`
}

func newAgentStatusCmd(a *app) *cobra.Command {
	var dir string
	c := &cobra.Command{
		Use:   "status",
		Short: "Состояние агента: порт, сертификат, базы, файлы, операции",
		Long: `Показывает агента на этом сервере: порт, отпечаток сертификата, базы, место под файлы, операции.
Что не так с настройкой и как исправить, скажет one doctor.`,
		Example: `  one agent status
  one agent status --agent-dir D:\one-agent --json`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			cfg, err := agent.LoadConfig(dir)
			if err != nil {
				return err
			}
			return a.showAgent(c, cfg)
		},
	}
	agentDir(c, &dir)
	return c
}

// showAgent prints the state of the agent on this machine.
func (a *app) showAgent(c *cobra.Command, cfg *agent.Config) error {
	st := agentStatus{
		Dir: cfg.Dir, Listen: cfg.Listen, Bases: cfg.Names(), Service: agent.ServiceState(),
		KeepFiles: cfg.Limits.KeepFiles.String(),
		Errors:    map[string]string{},
	}
	var err error
	if st.Fingerprint, err = agent.CertFingerprint(cfg.Path(agent.CertFile)); err != nil {
		st.Errors["fingerprint"] = err.Error()
	}
	if st.Secrets, err = cfg.Secrets.Mode(); err != nil {
		st.Errors["secrets"] = err.Error()
	}
	users, err := agent.OpenUsers(cfg.Path(agent.UsersFile)).List()
	if err != nil {
		st.Errors["users"] = err.Error()
	}
	for _, u := range users {
		if u.Active(time.Now()) {
			st.Users++
		}
	}
	if st.Files, err = agent.FilesUsage(cfg); err != nil {
		st.Errors["files"] = err.Error()
	}
	st.Answers, st.Running = probe(c.Context(), cfg)
	if s, err := agent.ReadState(cfg); err == nil {
		st.State = s
	}
	if len(st.Errors) == 0 {
		st.Errors = nil
	}
	if a.json {
		return printJSON(c, st)
	}
	return printAgentStatus(c.OutOrStdout(), st)
}

// probe asks the agent's /healthz on this machine, trusting only its own
// certificate: what it says, and whether it runs.
func probe(ctx context.Context, cfg *agent.Config) (string, bool) {
	addr, err := localAddr(cfg.Listen)
	if err != nil {
		return err.Error(), false
	}
	fingerprint, err := agent.CertFingerprint(cfg.Path(agent.CertFile))
	if err != nil {
		return err.Error(), false
	}
	ctx, cancel := context.WithTimeout(ctx, agentLimit)
	defer cancel()
	h, err := agent.Healthz(ctx, "https://"+addr, agent.PinnedTLS(fingerprint))
	switch {
	case err != nil:
		return "не отвечает: " + err.Error(), false
	case h.Status == http.StatusOK:
		return "отвечает, версия " + h.Version, true
	case h.Status == http.StatusForbidden:
		return "слушает, но " + addr + " не в allow-from", true
	}
	return fmt.Sprintf("отвечает %d", h.Status), true
}

// localAddr is where on this machine one finds the agent that listens on
// listen.
func localAddr(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", fmt.Errorf("listen %s: %w", listen, err)
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port), nil
}

func printAgentStatus(w io.Writer, st agentStatus) error {
	t := columns(w)
	row := func(k, v string) { _, _ = fmt.Fprintf(t, "%s\t%s\n", k, v) }
	row("каталог", st.Dir)
	row("слушает", st.Listen+", "+st.Answers)
	row("служба", st.Service)
	row("отпечаток", st.Fingerprint)
	row("базы", strconv.Itoa(len(st.Bases))+": "+strings.Join(st.Bases, ", "))
	row("секреты", modeText[st.Secrets])
	row("ключи", "действующих "+strconv.Itoa(st.Users))
	keep := "не удаляются (limits.keep-files)"
	if st.KeepFiles != "0s" {
		keep = "старше " + st.KeepFiles + " удаляются"
	}
	row("файлы", fmt.Sprintf("%d, %s, %s", st.Files.Count, st.Files.Text, keep))
	if s := st.State; s != nil && !st.Running {
		row("процесс", fmt.Sprintf("не работает; последний был %d, состояние от %s", s.PID,
			s.Updated.Local().Format("02.01 15:04:05")))
	}
	if s := st.State; s != nil && st.Running {
		row("процесс", fmt.Sprintf("%d, %s, с %s (обновлено %s)", s.PID, s.Version,
			s.Started.Local().Format("02.01 15:04"), s.Updated.Local().Format("15:04:05")))
		for _, n := range st.Bases {
			cs := s.Conns[n]
			state := "закрыто"
			if cs.Open {
				state = "открыто"
			}
			if cs.Busy {
				state = "запрос идет"
			}
			row("  "+n, fmt.Sprintf("%s, вызовов %d", state, cs.Calls))
		}
		for _, op := range s.Ops {
			row("  "+op.ID, fmt.Sprintf("%s %s %s %s", op.Op, op.Base, op.User, op.State))
		}
	}
	for k, v := range st.Errors {
		row("ошибка "+k, v)
	}
	return t.Flush()
}

func newAgentKeyCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "key",
		Short: "Ключи агента: кому, какие права, на какие базы",
		Long: `Кому можно к агенту, с какими правами и на какие базы. Ключ печатается один раз, при add и rotate,
агент хранит только его отпечаток.

  read       читать и выгружать .cf
  act        менять базы и сеансы, кроме рабочих
  prod-act   то же на рабочих базах
  metrics    только /metrics`,
		Example: `  one agent key add alice --scope read,act --bases '*'
  one agent key ls
  one agent key revoke alice`,
	}
	c.AddCommand(newAgentKeyAddCmd(a), newAgentKeyLsCmd(a), newAgentKeyRotateCmd(a), newAgentKeyRevokeCmd(a))
	return c
}

// agentUsers are the users of the agent in dir, an absolute path.
func agentUsers(dir string) (*agent.Users, error) {
	if !fileflow.Exists(filepath.Join(dir, agent.ConfigFile)) {
		return nil, config.NotFound("агент в %s не настроен: one agent init --agent-dir %s", dir, dir)
	}
	return agent.OpenUsers(filepath.Join(dir, agent.UsersFile)), nil
}

// printKey prints a new key once: alone on stdout, so that it goes into a
// password manager by a pipe, and nowhere else.
func (a *app) printKey(c *cobra.Command, name, key string) error {
	if a.json {
		return printJSON(c, map[string]string{"name": name, "key": key})
	}
	say(a, c, "ключ %s показан один раз: сохраните его в менеджер паролей, не в чаты и письма", name)
	_, err := fmt.Fprintln(c.OutOrStdout(), key)
	return err
}

func newAgentKeyAddCmd(a *app) *cobra.Command {
	var dir, expires string
	var scopes, bases []string
	c := &cobra.Command{
		Use:   "add <имя> [--bases <базы>]",
		Short: "Новый ключ для имени",
		Long: `Выдает ключ человеку, машине или программе и печатает его один раз: сразу сохраните. Без имени в
терминале спросит имя, права и базы.`,
		Example: `  one agent key add alice --scope read,act --bases '*'
  one agent key add bot --scope read --bases '*-prod' --expires 90d`,
		Args: func(c *cobra.Command, argv []string) error {
			if len(argv) == 0 && a.whom(c) != nil {
				return nil
			}
			return args(1, 1)(c, argv)
		},
		RunE: func(c *cobra.Command, argv []string) error {
			cfg, err := toChange(dir)
			if err != nil {
				return err
			}
			name := strings.Join(argv, "")
			var until *time.Time
			if expires != "" {
				t, err := parseExpires(expires, time.Now())
				if err != nil {
					return usageError{err}
				}
				until = &t
			}
			if len(argv) == 0 {
				ask, given := a.whom(c), c.Flags().Changed
				if name, err = askUser(ask, cfg, "кому выдать ключ, имя", false); err != nil {
					return err
				}
				if !given("scope") {
					if scopes, err = askScopes(ask); err != nil {
						return err
					}
				}
				if !given("bases") {
					list, err := ask.until("базы, имена и шаблоны через запятую", "*", nil)
					if err != nil {
						return err
					}
					bases = commaList(list)
				}
			}
			if a.preview {
				say(a, c, "ключ для %s: права %s, базы %s", name, strings.Join(scopes, ","), strings.Join(bases, " "))
				return nil
			}
			if err := a.addUser(c, cfg, name, scopes, bases, until); err != nil {
				return err
			}
			a.next(c, cfg)
			a.sayConnect(c, cfg)
			return nil
		},
	}
	agentDir(c, &dir)
	f := c.Flags()
	f.StringSliceVar(&scopes, "scope", []string{agent.ScopeRead}, "права: "+strings.Join(agent.Scopes, ", ")+"; по умолчанию read")
	f.StringSliceVar(&bases, "bases", nil, "базы: имена и шаблоны через запятую, '*', '*-prod'")
	f.StringVar(&expires, "expires", "", "срок: 90d, 720h или дата 2027-03-01, по умолчанию бессрочно")
	return c
}

// addUser adds a user and prints the key.
func (a *app) addUser(c *cobra.Command, cfg *agent.Config, name string, scopes, bases []string, until *time.Time) error {
	key, err := agent.OpenUsers(cfg.Path(agent.UsersFile)).Add(c.Context(), name, scopes, bases, until)
	if err != nil {
		return err
	}
	return a.printKey(c, name, key)
}

// sayConnect prints how one gets to the agent from another machine; the address
// only when init was told it or listen has it.
func (a *app) sayConnect(c *cobra.Command, cfg *agent.Config) {
	host, port, _ := calledBy(cfg, cfg.Listen)
	if ip, err := netip.ParseAddr(host); host == "localhost" || err == nil && ip.IsLoopback() {
		return // nobody comes from another machine
	}
	fp, err := agent.CertFingerprint(cfg.Path(agent.CertFile))
	if err != nil || host == "" {
		say(a, c, "на машине разработчика: one agent connect с адресом этого сервера, отпечаток покажет one agent status")
		return
	}
	name := strings.ToLower(cfg.Name)
	if agent.CheckName("агента", name) != nil {
		name = "srv1"
	}
	say(a, c, "на машине разработчика: one agent connect %s https://%s --fingerprint %s", name, net.JoinHostPort(host, port), fp)
}

// parseExpires reads a term from now (90d, 720h) or a date.
func parseExpires(s string, now time.Time) (time.Time, error) {
	if days, ok := strings.CutSuffix(s, "d"); ok {
		if n, err := strconv.Atoi(days); err == nil && n > 0 {
			return now.AddDate(0, 0, n).Truncate(time.Second), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return now.Add(d).Truncate(time.Second), nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil && t.After(now) {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("--expires %q: срок (90d, 720h) или дата в будущем (2027-03-01)", s)
}

// userRow is a user in agent key ls.
type userRow struct {
	*agent.User
	LastSeen *time.Time `json:"last_seen,omitempty"`
	State    string     `json:"state"`
}

func newAgentKeyLsCmd(a *app) *cobra.Command {
	var dir string
	c := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "Список имен и состояние их ключей",
		Long:    `Для каждого имени права, базы, состояние и срок ключа, последний вызов.`,
		Example: `  one agent key ls
  one agent key ls --json`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			users, err := agentUsers(dir)
			if err != nil {
				return err
			}
			list, err := users.List()
			if err != nil {
				return err
			}
			seen, err := agent.OpenAudit(filepath.Join(dir, agent.AuditFile)).LastSeen()
			if err != nil {
				return err
			}
			now := time.Now()
			rows := make([]userRow, 0, len(list))
			for _, u := range list {
				r := userRow{User: u, State: "действует"}
				if t, ok := seen[u.Name]; ok {
					r.LastSeen = &t
				}
				switch {
				case u.Revoked != nil:
					r.State = "отозван"
				case u.Expires != nil && !now.Before(*u.Expires):
					r.State = "истек"
				}
				rows = append(rows, r)
			}
			if a.json {
				return printJSON(c, rows)
			}
			t := columns(c.OutOrStdout())
			_, _ = fmt.Fprintln(t, "ИМЯ\tПРАВА\tБАЗЫ\tСОСТОЯНИЕ\tСРОК\tПОСЛЕДНИЙ ВЫЗОВ")
			for _, r := range rows {
				exp, last := "-", "-"
				if r.Expires != nil {
					exp = r.Expires.Local().Format("2006-01-02")
				}
				if r.LastSeen != nil {
					last = r.LastSeen.Local().Format("2006-01-02 15:04")
				}
				_, _ = fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Name, strings.Join(r.Scopes, ","),
					strings.Join(r.Bases, " "), r.State, exp, last)
			}
			return t.Flush()
		},
	}
	agentDir(c, &dir)
	return c
}

// userNames are the users of the agent, those without a key too: rotate gives
// them a new one.
func userNames(cfg *agent.Config) []string {
	users, _ := agent.OpenUsers(cfg.Path(agent.UsersFile)).List()
	var names []string
	for _, u := range users {
		names = append(names, u.Name)
	}
	return names
}

func newAgentKeyRevokeCmd(a *app) *cobra.Command {
	var dir string
	c := &cobra.Command{
		Use:   "revoke <имя>",
		Short: "Отзыв ключа имени",
		Long:  `Ключ перестает действовать сразу. Новый выдает one agent key rotate.`,
		Example: `  one agent key revoke alice
  one agent key revoke alice -n    что будет сделано`,
		Args: args(1, 1),
		RunE: func(c *cobra.Command, argv []string) error {
			users, err := agentUsers(dir)
			if err != nil {
				return err
			}
			if a.preview {
				say(a, c, "отозвать ключ %s", argv[0])
				return nil
			}
			if err := users.Revoke(c.Context(), argv[0]); err != nil {
				return err
			}
			say(a, c, "ключ %s отозван: агент отказывает ему со следующего запроса", argv[0])
			return nil
		},
	}
	agentDir(c, &dir)
	c.ValidArgsFunction = operands(completeSettings(&dir, userNames))
	return c
}

func newAgentKeyRotateCmd(a *app) *cobra.Command {
	var dir string
	c := &cobra.Command{
		Use:   "rotate <имя>",
		Short: "Замена ключа имени",
		Long:  `Выдает имени новый ключ и печатает его один раз, старый перестает работать.`,
		Example: `  one agent key rotate alice
  one agent key rotate alice | clip    ключ сразу в буфер обмена`,
		Args: args(1, 1),
		RunE: func(c *cobra.Command, argv []string) error {
			users, err := agentUsers(dir)
			if err != nil {
				return err
			}
			if a.preview {
				say(a, c, "новый ключ %s", argv[0])
				return nil
			}
			key, err := users.Rotate(c.Context(), argv[0])
			if err != nil {
				return err
			}
			return a.printKey(c, argv[0], key)
		},
	}
	agentDir(c, &dir)
	c.ValidArgsFunction = operands(completeSettings(&dir, userNames))
	return c
}
