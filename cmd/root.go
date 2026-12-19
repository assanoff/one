// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

// Package cmd is the command tree of one: the flags, the help and the
// configuration. The work itself is done by the project, prod, config and
// platform packages.
package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/assanoff/one/config"
)

// Version is stamped at build time: -ldflags "-X github.com/assanoff/one/cmd.Version=v0.1.0".
var Version = ""

// docs is where the help points for the rest.
const docs = "https://github.com/assanoff/one#readme"

// app is the state one run of the tree shares: the global flags and the
// configuration read from them.
type app struct {
	v   *viper.Viper
	cfg *config.Config

	dir        string // -C
	configFile string // --config
	platform   string
	timeout    time.Duration
	preview    bool
	quiet      bool
	verbose    bool
	json       bool
}

// NewRootCmd builds the whole tree, fresh on every call.
func NewRootCmd() *cobra.Command {
	a := &app{v: viper.New()}
	root := &cobra.Command{
		Use:   "one",
		Short: "Конфигурации и базы 1С: git, Конфигуратор, прод",
		Long: `one ведёт конфигурации 1С в git:

  X (git, XML-выгрузка) ──deploy──▶ X-dev ──release──▶ X-<дата>-<коммит>.cf ──▶ X, прод

Проект — каталог git с XML-выгрузкой конфигурации; внутри него база
выбирается сама: X-dev для работы с конфигурацией, X для данных, X-prod для
сверки с продом. Базу задают -b, .env проекта (ONE_IB_PATH) или файл
настроек; файловые базы по соглашению лежат в <home>, проекты — в <conf>.
Каталоги, которые никто не задал, one не придумывает: команда, которой
нужен каталог, говорит, как его задать.`,
		Example: `  one status                 что с проектом: git, X-dev, прод
  one deploy --update-db     изменённые файлы → X-dev, проверка, обновление БД
  one release C:\1C\artifacts .cf из коммита в каталог выпусков`,
		Version:       version(),
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(c *cobra.Command, _ []string) error {
			return a.setup(c)
		},
	}
	root.SetVersionTemplate("one {{.Version}}\n")

	f := root.PersistentFlags()
	f.StringVarP(&a.dir, "dir", "C", "", "работать так, будто one запущен в этом каталоге")
	f.StringVar(&a.configFile, "config", "", "файл настроек (по умолчанию $ONE_CONFIG или ~/.config/one/config.yaml)")
	f.StringVar(&a.platform, "platform", "", "версия платформы или путь к 1cv8.exe (по умолчанию самая новая)")
	f.DurationVar(&a.timeout, "timeout", 0, "предел одного запуска платформы (по умолчанию 2h)")
	f.BoolVarP(&a.preview, "preview", "n", false, "показать команды и шаги, ничего не меняя")
	f.BoolVarP(&a.quiet, "quiet", "q", false, "только ошибки")
	f.BoolVarP(&a.verbose, "verbose", "v", false, "весь лог Конфигуратора, с шумом реструктуризации")
	f.BoolVar(&a.json, "json", false, "данные в stdout — JSON, ошибки в stderr — JSON")
	// --dry-run is the common name of --preview: it is taken too.
	root.SetGlobalNormalizationFunc(func(_ *pflag.FlagSet, name string) pflag.NormalizedName {
		if name == "dry-run" {
			name = "preview"
		}
		return pflag.NormalizedName(name)
	})
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return usageError{err}
	})

	root.AddGroup(
		&cobra.Group{ID: "flow", Title: "Проект (git с XML-выгрузкой):"},
		&cobra.Group{ID: "cfg", Title: "Конфигурация базы:"},
		&cobra.Group{ID: "data", Title: "Данные базы (COM):"},
		&cobra.Group{ID: "ib", Title: "Базы, расширения, обработки:"},
		&cobra.Group{ID: "srv", Title: "Сервер 1С:"},
		&cobra.Group{ID: "info", Title: "Справочное:"},
	)
	for _, c := range []*cobra.Command{
		newStatusCmd(a), newDeployCmd(a), newReleaseCmd(a), newInitCmd(a), newPullCmd(a), newPushCmd(a),
	} {
		c.GroupID = "flow"
		root.AddCommand(c)
	}
	cfg := newCfgCmd(a)
	cfg.GroupID = "cfg"
	root.AddCommand(cfg)
	for _, c := range []*cobra.Command{
		newQueryCmd(a), newMetadataCmd(a), newDescribeCmd(a), newExecCmd(a), newCallCmd(a), newRunCmd(a), newMCPCmd(a),
	} {
		c.GroupID = "data"
		root.AddCommand(c)
	}
	for _, c := range []*cobra.Command{newBaseCmd(a), newExtCmd(a), newEpfCmd(a)} {
		c.GroupID = "ib"
		root.AddCommand(c)
	}
	ag := newAgentCmd(a)
	ag.GroupID = "srv"
	root.AddCommand(ag, newClusterCmd(a))
	for _, c := range []*cobra.Command{newPlatformCmd(a), newConfigCmd(a), newVersionCmd()} {
		c.GroupID = "info"
		root.AddCommand(c)
	}
	root.SetHelpCommandGroupID("info")
	root.SetCompletionCommandGroupID("info")
	russian(root)
	return root
}

// setup runs before every command: -C, then the configuration with its
// precedence flags > ONE_* > file > defaults.
func (a *app) setup(c *cobra.Command) error {
	if a.dir != "" {
		if err := os.Chdir(a.dir); err != nil {
			return usageError{err}
		}
	}
	v := a.v
	v.SetEnvPrefix("ONE")
	v.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	v.AutomaticEnv()
	// Unmarshal sees only the keys viper knows: every one gets a default.
	for _, k := range []string{"home", "conf", "artifacts", "prod-dir", "platform"} {
		v.SetDefault(k, "")
	}
	v.SetDefault("timeout", time.Duration(0))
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

	file := a.configFile
	if file == "" {
		file = configPath()
	}
	v.SetConfigFile(file)
	v.SetConfigType("yaml")
	if err := v.ReadInConfig(); err != nil {
		if _, statErr := os.Stat(file); statErr == nil || a.configFile != "" {
			return err
		}
	}
	cfg := &config.Config{}
	if err := v.Unmarshal(cfg); err != nil {
		return err
	}
	cfg.File = file
	if err := cfg.Fill(); err != nil {
		return err
	}
	a.cfg = cfg
	return nil
}

// configPath is where the configuration file is: $ONE_CONFIG, else
// $XDG_CONFIG_HOME/one/config.yaml, else ~/.config/one/config.yaml.
func configPath() string {
	if p := os.Getenv("ONE_CONFIG"); p != "" {
		return p
	}
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "one", "config.yaml")
}
