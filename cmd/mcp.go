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
		Long:  "Дает ИИ-клиенту данные и метаданные базы инструментами MCP.",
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
		Short: "MCP-сервер по stdio с данными базы",
		Long: `MCP-сервер по stdin/stdout, его запускает ИИ-клиент, например Claude Code. Инструменты: info, query,
metadata, describe, с --write еще write (не на рабочей базе). В .mcp.json:
  "shop": {"type": "stdio", "command": "one", "args": ["mcp", "serve", "-b", "shop"]}

Соединение с базой открывает первый вызов, а закрывает срок без вызовов, --idle-close.`,
		Example: `  one mcp serve -b shop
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
	a.baseFlag(c, &base, readable, notData)
	f := c.Flags()
	f.BoolVar(&write, "write", false, "инструмент write: изменять, создавать, проводить объекты")
	f.IntVar(&limit, "limit", mcpserver.DefaultLimit, fmt.Sprintf("число: строк в ответе query, по умолчанию %d", mcpserver.DefaultLimit))
	f.DurationVar(&idle, "idle-close", 5*time.Minute, "срок: закрыть соединение после него без вызовов, по умолчанию 5m, 0 не закрывать")
	return c
}
