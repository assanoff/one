// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

// Package cmd is the command tree of one: the flags, the help and the
// configuration. The work itself is done by the project, prod, config and
// platform packages.
package cmd

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/fileflow"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/trace"
)

// Version is stamped at build time: -ldflags "-X github.com/assanoff/one/cmd.Version=v0.1.0".
var Version = ""

// app is the state one run of the tree shares: the global flags and the
// configuration read from them.
type app struct {
	v   *viper.Viper
	cfg *config.Config

	from   string // what says where the settings file is
	unread error  // the file could not be read, all of it or a part
	wrong  error  // there is no such file, or keys and descriptions in it are wrong

	unknown []config.UnknownKey // the keys of wrong

	line []string // the call with the answers of a person in it, nil before the first

	log   *slog.Logger    // of --debug
	taken map[string]bool // the bases it has told of

	dir        string // -C
	configFile string // --config
	platform   string
	preview    bool
	planned    bool // a line of a plan is told
	quiet      bool
	verbose    bool
	debug      bool
	json       bool
}

// The help and Tab list the commands as they are added: those of every day,
// then in the order of the work, those that only look before those that change
// something.
func init() {
	cobra.EnableCommandSorting = false
}

// NewRootCmd builds the whole tree, fresh on every call.
func NewRootCmd() *cobra.Command {
	a := &app{v: viper.New(), log: slog.New(slog.DiscardHandler), taken: map[string]bool{}}
	root := &cobra.Command{
		Use:           "one",
		Short:         "Командный интерфейс для баз 1С",
		Long:          `Команды для баз 1С: конфигурация, данные, сеансы, git. Без команды: состояние и следующий шаг.`,
		Version:       version(),
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(c *cobra.Command, _ []string) error {
			return a.setup(c)
		},
		RunE: func(c *cobra.Command, _ []string) error {
			return a.alone(c)
		},
	}
	root.SetVersionTemplate("one {{.Version}}\n")

	f := root.PersistentFlags()
	f.SortFlags = false
	f.BoolVarP(&a.preview, "preview", "n", false, "план: шаги словами, ничего не меняя (или --dry-run); строки 1cv8 с --debug")
	f.BoolVar(&a.json, "json", false, "данные в stdout и ошибка в stderr в JSON")
	f.BoolVarP(&a.quiet, "quiet", "q", false, "только ошибки")
	f.BoolVarP(&a.verbose, "verbose", "v", false, "весь лог Конфигуратора")
	f.BoolVar(&a.debug, "debug", false, "что вызывает one (1cv8, git, COM, агент) и сколько это длится, в stderr")
	f.StringVarP(&a.dir, "dir", "C", "", "каталог: работать как из него")
	f.StringVar(&a.configFile, "config", "", "файл: настройки, по умолчанию $ONE_CONFIG или ~/.config/one/config.yaml")
	f.StringVar(&a.platform, "platform", "", "версия: платформы или путь к 1cv8.exe, по умолчанию самая новая")
	f.Duration("timeout", 0, "срок: предел запуска платформы и ожидания занятой базы у агента, по умолчанию 2h")
	// --dry-run is the common name of --preview: it is taken too.
	root.SetGlobalNormalizationFunc(func(_ *pflag.FlagSet, name string) pflag.NormalizedName {
		if name == "dry-run" {
			name = "preview"
		}
		return pflag.NormalizedName(name)
	})
	root.SetFlagErrorFunc(flagError)

	group(root, "daily", "Каждый день:", newStatusCmd(a), newLoadCmd(a), newReleaseCmd(a), newPushCmd(a), newQueryCmd(a),
		newBasesCmd(a, "one ls"))
	group(root, "flow", "Проект (git с XML-выгрузкой):", newInitCmd(a), newDiffCmd(a), newPullCmd(a))
	group(root, "base", "База:", newDescribeCmd(a), newExecCmd(a), newCallCmd(a), newRunCmd(a), newMCPCmd(a),
		newBaseCmd(a), newCfgCmd(a), newExtCmd(a), newEpfCmd(a))
	group(root, "srv", "Сервер 1С:", newAgentCmd(a), newSessionCmd(a), newJobCmd(a))
	group(root, "info", "Справочное:", newBasesTopic(), newDoctorCmd(a), newConfigCmd(a), newPlatformCmd(a), newVersionCmd())
	root.SetHelpCommandGroupID("info")
	root.SetCompletionCommandGroupID("info")
	russian(root)
	noFiles(root)
	a.questions(root)
	return root
}

// group adds the commands to c under a title of its help.
func group(c *cobra.Command, id, title string, subs ...*cobra.Command) {
	c.AddGroup(&cobra.Group{ID: id, Title: title})
	for _, sub := range subs {
		sub.GroupID = id
		c.AddCommand(sub)
	}
}

// setup runs before every command: --debug, -C, then the settings. What is
// wrong with them is the error of a command that works by them; those that
// only show or check them go on (anySettings).
func (a *app) setup(c *cobra.Command) error {
	a.startDebug(c)
	if a.dir != "" {
		if err := os.Chdir(a.dir); err != nil {
			return usageError{err}
		}
		a.dir = "" // a question runs setup again, for the words of Tab
	}
	if err := a.load(c); err != nil {
		return err
	}
	trace.Log(c.Context(), "настройки", "файл", a.cfg.File, "откуда", a.from, "есть", fileflow.Exists(a.cfg.File))
	if anySettings(c) {
		return nil
	}
	return cmp.Or(a.unread, a.wrong)
}

// anySettings reports whether c works whatever is wrong with the settings.
func anySettings(c *cobra.Command) bool {
	_, path, _ := strings.Cut(c.CommandPath(), " ")
	switch path {
	case "", // alone looks at them itself
		"config view", "doctor", "version", "help",
		cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd:
		return true
	}
	return strings.HasPrefix(path, "completion")
}

// startDebug puts the log of --debug into the context of the command:
// standard error, -q or not.
func (a *app) startDebug(c *cobra.Command) {
	if v := os.Getenv("ONE_DEBUG"); v != "" && v != "0" && v != "false" && !c.Flags().Changed("debug") {
		a.debug = true
	}
	if a.debug {
		c.SetContext(trace.With(c.Context(), slog.New(trace.NewLines(c.ErrOrStderr()))))
	}
	a.log = trace.From(c.Context())
}

// load reads the settings with their precedence, flags > ONE_* > file >
// defaults. A file it cannot read is left in a.unread; one that a person
// named and that is not there, a key one does not know and a wrong
// description in a.wrong: what could be read is in a.cfg.
func (a *app) load(c *cobra.Command) error {
	v := a.v
	v.SetEnvPrefix("ONE")
	v.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	v.AutomaticEnv()
	// Unmarshal sees only the keys viper knows: every one gets a default.
	for _, k := range []string{"home", "conf", "artifacts", "prod-dir", "platform"} {
		v.SetDefault(k, "")
	}
	for _, k := range []string{"timeout", "agent-wait", "tab-wait", "link-wait"} {
		v.SetDefault(k, time.Duration(0))
	}
	if err := v.BindPFlag("platform", c.Flags().Lookup("platform")); err != nil {
		return err
	}
	if err := v.BindPFlag("timeout", c.Flags().Lookup("timeout")); err != nil {
		return err
	}
	if f := c.Flags().Lookup("prod-dir"); f != nil {
		if err := v.BindPFlag("prod-dir", f); err != nil {
			return err
		}
	}

	file, from := configPath()
	if a.configFile != "" {
		file, from = a.configFile, fromFlag
	}
	a.cfg, a.from, a.unread, a.wrong = &config.Config{File: file}, from, nil, nil
	var wrong []error
	data, err := os.ReadFile(file)
	switch {
	case err == nil:
	case !os.IsNotExist(err):
		a.unread = err
	case from == fromFlag || from == fromEnv:
		wrong = append(wrong, usageError{a.noFile()})
	}
	v.SetConfigType("yaml")
	if err := v.ReadConfig(bytes.NewReader(data)); err != nil {
		a.unread = fmt.Errorf("%s: %w", file, err)
	}
	if err := v.Unmarshal(a.cfg); err != nil {
		a.unread = cmp.Or(a.unread, fmt.Errorf("%s: %w", file, err))
	}
	a.unknown = config.UnknownKeys(data)
	for _, k := range a.unknown {
		wrong = append(wrong, usageError{fmt.Errorf("%s: %w", file, k)})
	}
	if err := a.cfg.Fill(); err != nil {
		wrong = append(wrong, err)
	}
	a.wrong = errors.Join(wrong...)
	return nil
}

// What says where the settings file is when a person named it: a file that is
// not there is then a mistake, not a machine without settings.
const (
	fromFlag = "--config"
	fromEnv  = "$ONE_CONFIG"
)

// noFile is the error of a settings file a person named that is not there.
func (a *app) noFile() error {
	file := a.cfg.File
	if abs, err := filepath.Abs(file); err == nil {
		file = abs
	}
	return fmt.Errorf("нет файла настроек %s (%s): исправьте путь или создайте файл, образец в examples/config",
		file, a.from)
}

// configPath is where the configuration file is ($ONE_CONFIG, else
// $XDG_CONFIG_HOME/one/config.yaml, else ~/.config/one/config.yaml) and
// what says so.
func configPath() (file, from string) {
	if p := os.Getenv("ONE_CONFIG"); p != "" {
		return p, fromEnv
	}
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "one", "config.yaml"), "$XDG_CONFIG_HOME"
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "нет домашнего каталога"
	}
	return filepath.Join(home, ".config", "one", "config.yaml"), "по умолчанию"
}
