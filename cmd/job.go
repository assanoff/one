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
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/data"
	"github.com/assanoff/one/platform"
)

func newJobCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "job",
		Short: "Операции агентов: список, журнал, ожидание, файлы, отмена",
		Long: `Доставку, выгрузку и другую долгую работу на сервере 1С агент выполняет как
операцию: у нее есть номер, журнал и итог, и от соединения с one она не зависит.
С флагом -d команда запускает операцию, печатает ее номер и сразу выходит;
дальше операцию по номеру находит one job. Операции, запущенные без -d или со
страницы агента, видны здесь же.

Агент помнит операции со своего последнего запуска. Ключу нужно право read.
Номер ищется у агента --agent, а без него сразу у всех агентов из настроек;
сколько ждать ответа, задает agent-wait в файле настроек.`,
	}
	c.AddCommand(newJobLsCmd(a), newJobStatusCmd(a), newJobLogCmd(a), newJobWaitCmd(a), newJobGetCmd(a),
		newJobCancelCmd(a))
	return c
}

// detachFlag is -d of a command whose work is one operation of an agent.
func detachFlag(c *cobra.Command, p *bool) {
	c.Flags().BoolVarP(p, "detach", "d", false,
		"для базы через агента: запустить операцию, напечатать ее номер и выйти; дальше one job")
}

// notDetached refuses -d for a base that one works on itself: the work would
// end with the command.
func notDetached(b *config.Base, detach bool) error {
	if !detach || b.Agent != nil {
		return nil
	}
	return config.Refused("база %s не через агента, а в фоне (-d) пока идут только операции агента: повторите без -d", b.Name)
}

// detachedBase is the base a cfg command works on with -d: one through an
// agent, or the error the command would end with.
func (a *app) detachedBase(c *cobra.Command, name string) (*config.Base, error) {
	b, err := a.resolve(name, config.KindDev)
	switch {
	case err != nil:
		return nil, err
	case b.Agent == nil && b.CF == "":
		return nil, notDetached(b, true)
	case b.Agent != nil && name != "":
		return b, nil
	}
	_, err = a.project(c, name, false) // takes neither a .cf nor an agent's
	return nil, err
}

// background reports whether the command leaves its operation to the agent.
// With -n it does not: the plan is wanted at once.
func (a *app) background(c *cobra.Command, detach bool) bool {
	if detach && a.preview {
		say(a, c, "с -n в фон ничего не уходит: печатается план")
		return false
	}
	return detach
}

// startedJob is what a command with -d leaves to a script.
type startedJob struct {
	ID    string `json:"id"`
	Op    string `json:"op"`
	Base  string `json:"base"`
	Agent string `json:"agent"`
	State string `json:"state"`
}

// detach starts an operation on the agent and leaves it there: its number is
// all that goes to stdout.
func (a *app) detach(c *cobra.Command, b *config.Base, cl *agent.Client, req agent.OpRequest) error {
	return a.detachWith(c, b, cl, req, "", nil)
}

// detachWith is detach of an operation on the file remote just uploaded, ""
// for none: the file stays there, for nobody waits to delete it, unless the
// operation does not start. notes are what the command would have done after.
func (a *app) detachWith(c *cobra.Command, b *config.Base, cl *agent.Client, req agent.OpRequest,
	remote string, drop func(error), notes ...string,
) error {
	op, err := a.startOp(c, b, cl, req)
	if err != nil {
		if remote != "" {
			drop(err)
		}
		return err
	}
	if remote != "" {
		say(a, c, "переданный файл остается на агенте: %s; удаляется по сроку limits.keep-files или на странице Файлы", remote)
	}
	for _, n := range notes {
		say(a, c, "%s", n)
	}
	say(a, c, "журнал: one job log %s -f; дождаться: one job wait %s", op.ID, op.ID)
	if req.Op == "base.dump" || req.Op == "cfg.dump" {
		say(a, c, "когда закончится, скачать файл: one job get %s", op.ID)
	}
	if a.json {
		return printJSON(c, startedJob{ID: op.ID, Op: req.Op, Base: b.Name, Agent: b.Agent.Name, State: op.State})
	}
	_, err = fmt.Fprintln(c.OutOrStdout(), op.ID)
	return err
}

// job is an operation and the agent it is on.
type job struct {
	Agent string `json:"agent"`
	agent.Op
}

// what is the operation in a word; one of -n only shows its plan.
func (j *job) what() string {
	if j.Preview {
		return j.Op.Op + " -n"
	}
	return j.Op.Op
}

// took is how long the operation ran, or runs by now: by the clocks of both
// machines, which may differ.
func (j *job) took() time.Duration {
	end := time.Now()
	if j.Finished != nil {
		end = *j.Finished
	}
	return max(0, end.Sub(j.Started)).Round(time.Second)
}

// under reports whether the operation has not ended yet.
func (j *job) under() bool { return j.Finished == nil }

// jobTime is how a moment of an operation is written.
const jobTime = "02.01 15:04:05"

// reply is what an agent answered.
type reply[T any] struct {
	agent *config.Agent
	cl    *agent.Client
	got   T
	err   error
}

// ask asks the agents all at once and gives the replies as they come. None is
// waited for longer than wait.
func ask[T any](ctx context.Context, agents []*config.Agent, wait time.Duration,
	f func(context.Context, *agent.Client) (T, error),
) <-chan reply[T] {
	replies := make(chan reply[T], len(agents)) // who listens may stop at the first
	var wg sync.WaitGroup
	for _, ag := range agents {
		wg.Go(func() {
			r := reply[T]{agent: ag}
			if r.cl, r.err = agentClient(ag); r.err == nil {
				ctx, cancel := context.WithTimeout(ctx, wait)
				defer cancel()
				if r.got, r.err = f(ctx, r.cl); errors.Is(r.err, context.DeadlineExceeded) {
					r.err = fmt.Errorf("агент %s не ответил за %s (agent-wait)", ag.Name, wait)
				}
				r.err = unanswered(r.err)
			}
			replies <- r
		})
	}
	go func() {
		wg.Wait()
		close(replies)
	}()
	return replies
}

// asked are the agents a command asks: the one named, or else all of the
// settings.
func (a *app) asked(name string) ([]*config.Agent, error) {
	if name != "" || len(a.cfg.Agents) < 2 {
		ag, err := a.agentNamed(name)
		return []*config.Agent{ag}, err
	}
	var all []*config.Agent
	for _, name := range slices.Sorted(maps.Keys(a.cfg.Agents)) {
		ag, err := a.agentNamed(name)
		if err != nil {
			return nil, err
		}
		all = append(all, ag)
	}
	return all, nil
}

// findJob finds an operation by its number: on the agent named, or on the one
// that has it. Whether another agent answers matters only when none does.
func (a *app) findJob(ctx context.Context, c *cobra.Command, agentName, id string) (*job, *agent.Client, error) {
	if strings.TrimSpace(id) == "" {
		return nil, nil, wrongCall(c, "номер операции пустой")
	}
	agents, err := a.asked(agentName)
	if err != nil {
		return nil, nil, err
	}
	asking, cancel := context.WithCancel(ctx)
	defer cancel()
	var without []string
	var silent []error
	for r := range ask(asking, agents, a.cfg.AgentWait, func(ctx context.Context, cl *agent.Client) (*agent.Op, error) {
		return cl.Op(ctx, id)
	}) {
		switch {
		case r.err == nil:
			return &job{Agent: r.agent.Name, Op: *r.got}, r.cl, nil
		case errors.Is(r.err, config.ErrNotFound):
			without = append(without, r.agent.Name)
		default:
			silent = append(silent, r.err)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if len(without) == 0 {
		return nil, nil, errors.Join(silent...)
	}
	slices.Sort(without)
	also := ""
	if len(silent) > 0 {
		also = "\nне ответили, и она может быть у них:\n" + errors.Join(silent...).Error()
	}
	return nil, nil, noJob(id, strings.Join(without, ", "), also)
}

// noJob is the error of an operation the agents do not know; also is what
// goes after it.
func noJob(id, agents, also string) error {
	return config.NotFound("нет операции %s (агент %s): агент помнит операции только со своего последнего запуска%s",
		id, agents, also)
}

// jobAgentFlag is --agent of the commands on operations.
func (a *app) jobAgentFlag(c *cobra.Command, p *string) {
	c.Flags().StringVar(p, "agent", "", "только этот агент (по умолчанию все из настроек)")
	_ = c.RegisterFlagCompletionFunc("agent", a.completeAgent)
}

// running are the operations of an agent under way, withFiles those that left
// files which are still there.
func running(ctx context.Context, cl *agent.Client) ([]agent.Op, error) {
	return cl.Ops(ctx, agent.StateRunning, "")
}

func withFiles(ctx context.Context, cl *agent.Client) ([]agent.Op, error) {
	ops, err := cl.Ops(ctx, "", "")
	if err != nil {
		return nil, err
	}
	files, err := cl.Files(ctx)
	there := map[string]bool{}
	for _, f := range files {
		there[f.Name] = true
	}
	return slices.DeleteFunc(ops, func(op agent.Op) bool {
		return op.Finished == nil || !slices.ContainsFunc(op.Files, func(f string) bool { return there[f] })
	}), err
}

// completeJob offers the numbers of the operations ops gives. An agent that
// does not answer soon has none to offer.
func (a *app) completeJob(agentName *string, ops func(context.Context, *agent.Client) ([]agent.Op, error)) cobra.CompletionFunc {
	return func(c *cobra.Command, _ []string, typed string) ([]cobra.Completion, cobra.ShellCompDirective) {
		const none = cobra.ShellCompDirectiveNoFileComp
		if a.setup(c) != nil {
			return nil, none
		}
		agents, err := a.asked(*agentName)
		if err != nil {
			return nil, none
		}
		var words []cobra.Completion
		for r := range ask(c.Context(), agents, a.cfg.TabWait, ops) {
			for _, op := range r.got {
				j := job{Agent: r.agent.Name, Op: op}
				words = append(words, cobra.CompletionWithDesc(j.ID,
					fmt.Sprintf("%s %s, %s, %s", j.what(), j.Base, j.State, j.Started.Local().Format(jobTime))))
			}
		}
		return begin(words, typed), none
	}
}

func newJobLsCmd(a *app) *cobra.Command {
	var agentName, base, state string
	c := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "Список операций агентов",
		Long: `Операции, которые агенты помнят со своего последнего запуска, новые сверху: номер,
операция, база, состояние, начало, длительность, чей ключ, агент. Состояния:
queued в очереди, running идет, done выполнена, failed ошибка, canceled прервана.
Планов (-n) в списке нет: они ничего не делали; one job log <номер> их печатает.

Все агенты из настроек опрашиваются одновременно, -b спрашивает только агента
этой базы. Агент, который не ответил за agent-wait, назван в stderr, остальные
операции печатаются; код 1, только если не ответил ни один.

В конвейере нет заголовка, поля через табуляцию. В --json нет результатов
операций, их печатает one job status.`,
		Example: `  one job ls
  one job ls -b shop-prod
  one job ls --state running --json`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			if state != "" && !slices.Contains(agent.States, state) {
				return wrongCall(c, "--state %s: нужно %s", state, strings.Join(agent.States, ", "))
			}
			name := base
			var agents []*config.Agent
			var err error
			if base != "" && agentName == "" {
				b, _, err := a.agentBase(base, "список операций")
				if err != nil {
					return err
				}
				name, agents = b.Name, []*config.Agent{b.Agent}
			} else if agents, err = a.asked(agentName); err != nil {
				return err
			}
			jobs := []job{}
			var silent []error
			for r := range ask(c.Context(), agents, a.cfg.AgentWait, func(ctx context.Context, cl *agent.Client) ([]agent.Op, error) {
				return cl.Ops(ctx, state, name)
			}) {
				if r.err != nil {
					silent = append(silent, r.err)
				}
				for _, op := range r.got {
					if op.Preview { // it did nothing
						continue
					}
					op.Result = nil
					jobs = append(jobs, job{Agent: r.agent.Name, Op: op})
				}
			}
			if err := c.Context().Err(); err != nil {
				return err
			}
			if len(silent) == len(agents) {
				return errors.Join(silent...)
			}
			for _, err := range silent { // with -q too: the list is not whole
				_, _ = fmt.Fprintf(c.ErrOrStderr(), "%v\n", err)
			}
			slices.SortStableFunc(jobs, func(x, y job) int {
				return cmp.Or(y.Started.Compare(x.Started), strings.Compare(y.ID, x.ID))
			})
			return a.printJobs(c, jobs)
		},
	}
	a.jobAgentFlag(c, &agentName)
	a.baseFlagAs(c, &base, viaAgent, "только операции этой базы; с --agent имя базы у агента")
	c.Flags().StringVar(&state, "state", "", "только в этом состоянии: "+strings.Join(agent.States, ", "))
	_ = c.RegisterFlagCompletionFunc("state", cobra.FixedCompletions(agent.States, cobra.ShellCompDirectiveNoFileComp))
	return c
}

func (a *app) printJobs(c *cobra.Command, jobs []job) error {
	if a.json {
		return printJSON(c, jobs)
	}
	w := columns(c.OutOrStdout())
	if isTerminal(c.OutOrStdout()) && len(jobs) > 0 {
		_, _ = fmt.Fprintln(w, "НОМЕР\tОПЕРАЦИЯ\tБАЗА\tСОСТОЯНИЕ\tНАЧАЛО\tДЛИТЕЛЬНОСТЬ\tКТО\tАГЕНТ")
	}
	for _, j := range jobs {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", j.ID, j.what(), j.Base, j.State,
			j.Started.Local().Format(jobTime), j.took(), j.User, j.Agent)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if len(jobs) == 0 {
		say(a, c, "операций нет: агент помнит их только со своего последнего запуска")
	}
	return nil
}

func newJobStatusCmd(a *app) *cobra.Command {
	var agentName string
	c := &cobra.Command{
		Use:   "status <номер>",
		Short: "Одна операция: состояние, ошибка, файлы, результат",
		Long: `Печатает, что за операция, ее состояние, начало и длительность, файлы, которые она
оставила на агенте (их скачивает one job get), ошибку и результат: сообщения и
значение кода, отчет о сравнении, что изменит F7 после доставки. Код 0 и тогда,
когда операция кончилась ошибкой: ее код дает one job wait.`,
		Example: `  one job status op_06B9QASGPR14N0CF
  one job status op_06B9QASGPR14N0CF --json`,
		Args: args(1, 1),
		RunE: func(c *cobra.Command, operands []string) error {
			j, _, err := a.findJob(c.Context(), c, agentName, operands[0])
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(c, j)
			}
			return a.printJob(c, j)
		},
	}
	a.jobAgentFlag(c, &agentName)
	c.ValidArgsFunction = operands(a.completeJob(&agentName, running))
	return c
}

// printJob writes an operation for a person: a line a property, then what
// takes more than a line.
func (a *app) printJob(c *cobra.Command, j *job) error {
	out := c.OutOrStdout()
	w := columns(out)
	row := func(k, v string) { _, _ = fmt.Fprintf(w, "%s\t%s\n", k, v) }
	row("номер", j.ID)
	row("операция", j.what())
	row("база", j.Base)
	row("агент", j.Agent)
	row("кто", j.User)
	row("состояние", j.State)
	row("начало", j.Started.Local().Format(jobTime))
	if j.Finished != nil {
		row("конец", j.Finished.Local().Format(jobTime))
	}
	row("длительность", j.took().String())
	for _, f := range j.Files {
		row("файл", f)
	}
	if len(j.Undelivered) > 0 {
		row("оповещения", "не доставлены "+strings.Join(j.Undelivered, ", ")+"; причина в agent.log на сервере")
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if j.Error != nil {
		_, _ = fmt.Fprintf(out, "ошибка: %s\n", *j.Error)
	}
	return a.printJobResult(c, &j.Op)
}

// printJobResult prints what an operation found or did. A push and a rollback
// say it by a report; the commands of the others print their result as
// opResult does.
func (a *app) printJobResult(c *cobra.Command, op *agent.Op) error {
	if op.Result == nil {
		return nil
	}
	report := func(what string, r *platform.Comparison) error {
		if r == nil {
			return nil
		}
		text := "ничего"
		if !r.Same {
			text = "\n" + r.Report
		}
		_, err := fmt.Fprintf(c.OutOrStdout(), "%s: %s\n", what, text)
		return err
	}
	switch op.Op {
	case "push":
		var res agent.PushResult
		if err := op.Decode(&res); err != nil {
			return err
		}
		if op.State != agent.StateDone {
			return nil // the error has the report
		}
		return errors.Join(report("затерто непринятое", res.Unaccepted), report("изменит F7", res.Pending))
	case "cfg.rollback":
		var res agent.RollbackResult
		if err := op.Decode(&res); err != nil {
			return err
		}
		return report("убрано из основной конфигурации", res.Lost)
	case "data.exec", "data.call", "enterprise.run", "cfg.compare":
		return a.opResult(c, op, nil)
	}
	return printJSON(c, op.Result)
}

// opResult prints the result of an operation as the command that ran it does,
// and gives the error it ended with, err. Only the operations that find
// something out have one to print.
func (a *app) opResult(c *cobra.Command, done *agent.Op, err error) error {
	if done == nil || done.Result == nil {
		return err
	}
	decoded := func(v any, show func() error) error {
		if derr := done.Decode(v); derr != nil {
			return errors.Join(err, derr)
		}
		return show()
	}
	switch done.Op {
	case "data.exec", "data.call":
		var out data.ExecResult
		return decoded(&out, func() error {
			return cmp.Or(err, a.printExec(c, &out))
		})
	case "enterprise.run":
		var out platform.RunResult
		return decoded(&out, func() error { return a.printRun(c, &out, err) })
	case "cfg.compare":
		var res platform.Comparison
		return decoded(&res, func() error {
			return cmp.Or(err, a.printDiff(c, cfgDiff{First: res.First, Second: res.Second}, &res, diffOptions{}, true))
		})
	}
	return err
}

func newJobLogCmd(a *app) *cobra.Command {
	var agentName string
	var follow bool
	c := &cobra.Command{
		Use:        "log <номер>",
		SuggestFor: []string{"logs"},
		Short:      "Журнал операции",
		Long: `Печатает в stdout журнал операции: ее шаги и вывод Конфигуратора. У идущей операции
это то, что в нем уже есть; с -f новое печатается по мере появления, до конца
операции. Ctrl+C прекращает печать, а не операцию. Код 0, чем бы операция ни
кончилась.

Если связь с агентом прервалась, -f подключается снова и продолжает с того же
места. Нет связи дольше link-wait (файл настроек, 5m): код 124.

С --json журнал печатается целиком: {"id", "agent", "state", "log"}, с -f после
конца операции.`,
		Example: `  one job log op_06B9QASGPR14N0CF
  one job log op_06B9QASGPR14N0CF -f`,
		Args: args(1, 1),
		RunE: func(c *cobra.Command, operands []string) error {
			j, cl, err := a.findJob(c.Context(), c, agentName, operands[0])
			if err != nil {
				return err
			}
			var kept strings.Builder
			out := c.OutOrStdout()
			if a.json {
				out = &kept
			}
			if follow {
				if err := (&link{a: a, c: c}).follow(c.Context(), cl, j, out); err != nil {
					return a.lookedAway(c, j, err)
				}
				say(a, c, "операция %s: %s", j.ID, j.State)
			} else if err := a.logNow(c, cl, j, out); err != nil {
				return a.lookedAway(c, j, err)
			}
			if a.json {
				return printJSON(c, map[string]string{"id": j.ID, "agent": j.Agent, "state": j.State, "log": kept.String()})
			}
			return nil
		},
	}
	a.jobAgentFlag(c, &agentName)
	c.Flags().BoolVarP(&follow, "follow", "f", false, "печатать новое до конца операции")
	c.ValidArgsFunction = operands(a.completeJob(&agentName, running))
	return c
}

// logNow copies to out what the log of the operation has by now.
func (a *app) logNow(c *cobra.Command, cl *agent.Client, j *job, out io.Writer) error {
	log, whole, err := cl.Log(c.Context(), j.ID)
	if err != nil {
		return err
	}
	if !whole && j.under() {
		say(a, c, "агент %s старше, чем one здесь: журнал печатается до конца операции, как с -f", j.Agent)
	}
	_, err = io.Copy(out, log)
	return errors.Join(err, log.Close())
}

// lookedAway is the error of a command that only looks at an operation: it
// goes on without the look.
func (a *app) lookedAway(c *cobra.Command, j *job, err error) error {
	switch {
	case !j.under():
		return err
	case errors.Is(err, config.ErrNotFound): // it was started again
		return noJob(j.ID, j.Agent, "")
	case c.Context().Err() != nil:
		say(a, c, "операция %s идет дальше; прервать ее: one job cancel %s", j.ID, j.ID)
		return c.Context().Err()
	}
	return &lostError{j.ID, err}
}

// errStillRuns is the end of the wait before the end of the operation.
var errStillRuns = errors.New("операция еще идет")

func newJobWaitCmd(a *app) *cobra.Command {
	var agentName string
	var limit time.Duration
	c := &cobra.Command{
		Use:   "wait <номер>",
		Short: "Ожидание конца операции, код возврата как у ее команды",
		Long: `Ждет конца операции и завершается с тем же кодом, с каким завершилась бы команда
без -d: 0, если операция выполнена, иначе 1, 5 и другие. В stdout печатается то,
что напечатала бы та команда: сообщения и результат exec, call и run, отчет
one diff --pending. Файлы операции скачивает one job get. Доставку one push
сверяет с git только сам, без -d; здесь код говорит о доставке.

Ждет без предела. --for ограничивает ожидание. Общий флаг --timeout здесь ни при
чем: это предел запуска платформы. Ctrl+C прекращает ожидание, а не операцию.

Если связи с агентом нет или она прервалась, команда подключается снова и ждет
дальше: операция от связи не зависит.

Код 124: итог неизвестен, об операции он ничего не говорит, повторите one job wait.
Так бывает, когда за срок --for операция не кончилась и когда связи с агентом нет
дольше link-wait (файл настроек, 5m). Код 4: агент ответил, что операции не
знает: его перезапустили.`,
		Example: `  one job wait op_06B9QASGPR14N0CF
  one job wait op_06B9QASGPR14N0CF --for 10m
  id=$(one push --allow-prod -d) && one job wait $id`,
		Args: args(1, 1),
		RunE: func(c *cobra.Command, operands []string) error {
			if limit < 0 || limit == 0 && c.Flags().Changed("for") {
				return wrongCall(c, "--for %s: нужен срок больше 0, например 10m", limit)
			}
			j, err := a.waitJob(c, agentName, operands[0], limit)
			if err != nil {
				if a.json && errors.Is(err, errStillRuns) {
					return errors.Join(printJSON(c, j), err)
				}
				return err
			}
			err = failure(j.Agent, j.Op.Op, j.Base, &j.Op)
			if a.json {
				return errors.Join(printJSON(c, j), err)
			}
			if err == nil {
				say(a, c, "агент %s: %s %s: выполнено за %s", j.Agent, j.what(), j.Base, j.took())
			}
			if len(j.Files) > 0 {
				say(a, c, "файлы на агенте: %s; скачать: one job get %s", strings.Join(j.Files, ", "), j.ID)
			}
			if err == nil {
				err = a.waitedPush(c, j)
			}
			return a.opResult(c, &j.Op, err)
		},
	}
	a.jobAgentFlag(c, &agentName)
	c.Flags().DurationVar(&limit, "for", 0, "ждать не дольше: 30s, 10m, 2h (по умолчанию без предела)")
	c.ValidArgsFunction = operands(a.completeJob(&agentName, running))
	return c
}

// waitedPush says what is left to a person after a push that was waited for.
func (a *app) waitedPush(c *cobra.Command, j *job) error {
	b, err := a.resolve(j.Base, config.KindDev)
	if j.Op.Op != "push" || j.Preview || err != nil || b.Agent == nil || b.Agent.Name != j.Agent {
		return nil // a base of the agent this machine does not know
	}
	var res agent.PushResult
	if err := j.Decode(&res); err != nil {
		return err
	}
	a.sayPending(c, b, res.Pending)
	return nil
}

// waitJob finds the operation and waits for its end, not longer than limit, 0
// for as long as it takes. With an error the operation is as it was last
// seen, nil if it was not.
func (a *app) waitJob(c *cobra.Command, agentName, id string, limit time.Duration) (*job, error) {
	ctx := c.Context()
	if limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	var j *job
	var cl *agent.Client
	l := &link{a: a, c: c}
	err := l.hold(ctx, func() (err error) {
		j, cl, err = a.findJob(ctx, c, agentName, id)
		return err
	})
	if err == nil {
		l.back(j.Agent)
		if j.under() {
			err = l.follow(ctx, cl, j, io.Discard)
		}
	}
	switch over := ctx.Err() != nil && c.Context().Err() == nil; {
	case err == nil:
		return j, nil
	case over && (j == nil || !l.lost.IsZero()):
		why := cmp.Or(l.why, errors.New("агент не ответил"))
		return j, fmt.Errorf("%w: связи с агентом нет, ждали %s (--for): %w", errUnknown, limit, why)
	case over:
		return j, fmt.Errorf("%w: %s %s, операция %s, ждали %s", errStillRuns, j.what(), j.Base, j.ID, limit)
	case j == nil:
		return nil, err
	}
	return j, a.lookedAway(c, j, err)
}

func newJobGetCmd(a *app) *cobra.Command {
	var agentName, out string
	var rm bool
	c := &cobra.Command{
		Use:   "get <номер> [-o <файл|каталог>]",
		Short: "Скачивание файлов операции",
		Long: `Скачивает файлы, которые операция оставила на агенте: .dt от base dump, .cf от cfg
dump, основную конфигурацию до и после one push. Печатает пути в stdout по одному
в строке.

Без -o файлы попадают в текущий каталог под именами агента. -o задает файл, а
если это каталог или файлов несколько, каталог для них.

На агенте файлы остаются, пока не выйдет срок limits.keep-files (считается с
записи файла) или их не удалят на странице Файлы. --rm удаляет их там после
скачивания; ключу с правом read можно удалить только .cf своей операции cfg dump.`,
		Example: `  one job get op_06B9QASGPR14N0CF
  one job get op_06B9QASGPR14N0CF -o C:\Temp\shop.dt
  one job get op_06B9QASGPR14N0CF -o C:\Temp\ --rm`,
		Args: args(1, 1),
		RunE: func(c *cobra.Command, operands []string) error {
			j, cl, err := a.findJob(c.Context(), c, agentName, operands[0])
			switch {
			case err != nil:
				return err
			case j.under():
				return config.Refused("операция %s еще идет, ее файлы не готовы; дождаться: one job wait %s", j.ID, j.ID)
			case len(j.Files) == 0:
				return config.NotFound("у операции %s (%s %s, %s) файлов нет", j.ID, j.what(), j.Base, j.State)
			}
			paths, err := jobPaths(c, out, j.Files)
			if err != nil {
				return err
			}
			if err := a.getFiles(c, cl, j, paths); err != nil || a.preview {
				return err
			}
			if a.json {
				err = printJSON(c, map[string][]string{"files": paths})
			} else {
				_, err = fmt.Fprintln(c.OutOrStdout(), strings.Join(paths, "\n"))
			}
			if err != nil || !rm {
				return err
			}
			for _, name := range j.Files {
				if derr := deleteDump(c.Context(), cl, name); derr != nil {
					err = errors.Join(err, fmt.Errorf("%s скачан, но остался на агенте: %w", name, derr))
				}
			}
			return err
		},
	}
	a.jobAgentFlag(c, &agentName)
	outputFlag(c, &out, "файл или каталог (по умолчанию текущий каталог, имена как на агенте)")
	c.Flags().BoolVar(&rm, "rm", false, "удалить файлы на агенте, когда они скачаны")
	c.ValidArgsFunction = operands(a.completeJob(&agentName, withFiles))
	return c
}

// jobPaths are where the files of an operation go: out names the file, or the
// folder when it is one or there are many; "" is the current folder.
func jobPaths(c *cobra.Command, out string, files []string) ([]string, error) {
	st, err := os.Stat(out)
	isDir := out == "" || err == nil && st.IsDir() || os.IsPathSeparator(out[len(out)-1])
	switch {
	case !isDir && len(files) == 1:
		path, err := filepath.Abs(out)
		return []string{path}, err
	case !isDir && err == nil:
		return nil, wrongCall(c, "-o %s это файл, а у операции файлов %d: нужен каталог", out, len(files))
	}
	dir, err := filepath.Abs(out)
	paths := make([]string, len(files))
	for i, name := range files {
		paths[i] = filepath.Join(dir, filepath.Base(name))
	}
	return paths, err
}

// getFiles downloads the files of an operation to the paths.
func (a *app) getFiles(c *cobra.Command, cl *agent.Client, j *job, paths []string) error {
	for i, name := range j.Files {
		if a.preview {
			say(a, c, "скачать %s в %s", name, paths[i])
			continue
		}
		say(a, c, "скачиваю %s", name)
		err := cl.Download(c.Context(), name, paths[i])
		if errors.Is(err, config.ErrNotFound) {
			return config.NotFound("файла %s на агенте %s уже нет: его удалили или вышел срок limits.keep-files", name, j.Agent)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func newJobCancelCmd(a *app) *cobra.Command {
	var agentName string
	c := &cobra.Command{
		Use:   "cancel <номер>",
		Short: "Остановка операции",
		Long: `Прерывает операцию на агенте, как Ctrl+C в команде без -d: запущенный Конфигуратор
останавливается. Прервать операцию может тот, кто ее запустил, или ключ с правом
act на ее базу. --allow-prod и для рабочей базы не нужен: операция названа
номером, а остановка ничего на базу не приносит. Доставка, прерванная на загрузке,
могла изменить основную конфигурацию: это покажет one diff --pending
<база>.

Если операция уже кончилась, отказ (код 5).`,
		Example: `  one job cancel op_06B9QASGPR14N0CF
  one job cancel op_06B9QASGPR14N0CF -n   что будет остановлено`,
		Args: args(1, 1),
		RunE: func(c *cobra.Command, operands []string) error {
			j, cl, err := a.findJob(c.Context(), c, agentName, operands[0])
			if err != nil {
				return err
			}
			ended := func() error {
				return config.Refused("операция %s (%s %s) уже кончилась: %s", j.ID, j.what(), j.Base, j.State)
			}
			switch {
			case !j.under():
				return ended()
			case a.preview:
				say(a, c, "остановить %s %s, операция %s (агент %s)", j.what(), j.Base, j.ID, j.Agent)
				return nil
			}
			ctx, cancel := context.WithTimeout(c.Context(), a.cfg.AgentWait)
			defer cancel()
			if err := cl.Cancel(ctx, j.ID); err != nil {
				return err
			}
			done, err := cl.Follow(ctx, j.ID, io.Discard)
			switch {
			case c.Context().Err() != nil:
				return c.Context().Err()
			case err != nil: // the agent has taken it: the platform is slow to go
				say(a, c, "операция %s останавливается; чем кончилась, покажет one job status %s", j.ID, j.ID)
			case done.State != agent.StateCanceled:
				j.Op = *done
				return ended()
			default:
				j.Op = *done
				say(a, c, "операция %s прервана: %s %s", j.ID, j.what(), j.Base)
			}
			if slices.Contains([]string{"push", "cfg.load", "cfg.rollback"}, j.Op.Op) && !j.Preview {
				say(a, c, "изменилась ли основная конфигурация, покажет one diff --pending %s", j.Base)
			}
			if a.json {
				return printJSON(c, j)
			}
			return nil
		},
	}
	a.jobAgentFlag(c, &agentName)
	c.ValidArgsFunction = operands(a.completeJob(&agentName, running))
	return c
}
