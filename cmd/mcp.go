// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/mcpserver"
)

func newMCPCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "mcp",
		Short: "MCP-сервер для ИИ-агента",
	}
	c.AddCommand(newMCPServeCmd(a))
	return c
}

func newMCPServeCmd(a *app) *cobra.Command {
	var base string
	var write bool
	var limit int
	var idle time.Duration
	c := &cobra.Command{
		Use:   "serve",
		Short: "Данные базы для ИИ-агента по MCP (stdio)",
		Long: `MCP-сервер по stdin/stdout: клиент (Claude Code) запускает его сам. Инструменты
info, query, metadata, describe – те же, что у агента (/mcp/<база>), с теми же
аргументами и ответами; с --write – ещё write (изменить, создать, провести
объект – насколько позволяют права пользователя 1С).

Соединение с базой открывается при первом вызове и закрывается после
--idle-close без вызовов (сеанс 1С не висит в базе), при следующем вызове
открывается снова. Запросы и записи пишутся в stderr – его хранит клиент.

В .mcp.json:
  "shop": {"type": "stdio", "command": "one", "args": ["mcp", "serve", "-b", "shop"]}
` + dataLong,
		Example: `  one mcp serve -b shop
  one mcp serve -b shop-one --write
  claude mcp add shop -- one mcp serve -b shop`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			if limit < 1 || limit > mcpserver.MaxLimit {
				return usageError{fmt.Errorf("--limit %d: нужно от 1 до %d", limit, mcpserver.MaxLimit)}
			}
			if idle < 0 {
				return usageError{fmt.Errorf("--idle-close %s: нужно 0 (держать) или больше", idle)}
			}
			b, err := a.dataBase(c, base, write)
			if err != nil {
				return err
			}
			log := a.logger(c, true)
			var src mcpserver.Base
			if b.Agent != nil {
				cl, err := agentClient(b.Agent)
				if err != nil {
					return err
				}
				src = cl.Base(b.Name)
			} else {
				conn, err := open(b, idle, log)
				if err != nil {
					return err
				}
				defer conn.Close() //nolint:errcheck // the session ends with the process anyway
				src = conn
			}
			srv := mcpserver.New(src, mcpserver.Options{
				Name: "one", Version: version(), Write: write, Limit: limit, Logger: log,
			})
			log.Info("MCP-сервер", "база", b.Name, "запись", write)
			// The client closing stdin ends the session without an error,
			// once the requests read are answered; Ctrl-C ends it with
			// context.Canceled, which exits 130.
			return srv.Run(c.Context(), mcpserver.Stdio(c.InOrStdin(), c.OutOrStdout()))
		},
	}
	a.baseFlag(c, &base, readable)
	f := c.Flags()
	f.BoolVar(&write, "write", false, "инструмент write: изменять, создавать, проводить объекты (не на проде)")
	f.IntVar(&limit, "limit", mcpserver.DefaultLimit, "строк в ответе query, если запрос не просит другого")
	f.DurationVar(&idle, "idle-close", 5*time.Minute, "закрыть соединение после стольких минут без вызовов (0 – держать)")
	return c
}
