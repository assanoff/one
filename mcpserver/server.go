// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

// Package mcpserver offers the data of one base to an AI agent over MCP:
// info, query, metadata and describe, the tools of the MCP extension of the
// prod bases with the same arguments and results, so a client can be moved
// from one to the other by changing its address. With Write it adds write.
// The tools only call the data package; they hold no logic of their own.
package mcpserver

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/assanoff/one/data"
)

// Query limits: what a query returns unless it asks, and the most it may.
const (
	DefaultLimit = 500
	MaxLimit     = 5000
)

// Base is what the tools need of a base. *data.Conn is one; the agent's
// client will be another.
type Base interface {
	Info(ctx context.Context) (*data.Info, error)
	Query(ctx context.Context, in data.QueryRequest) (*data.QueryResult, error)
	Metadata(ctx context.Context, kind, contains string) ([]data.MetaItem, error)
	Describe(ctx context.Context, fullName string) (*data.MetaObject, error)
	Write(ctx context.Context, in data.WriteRequest) (*data.WriteResult, error)
}

// Options shape the server.
type Options struct {
	Name    string // the server's name for the client
	Version string
	Write   bool // offer the write tool
	Limit   int  // rows a query returns unless it asks; 0 = DefaultLimit
	// Logger hears every query and write; nil hears nothing. MCP clients
	// keep the server's standard error, so that is where it should go.
	Logger *slog.Logger
}

const instructions = `A 1C:Enterprise infobase over the COM connector.

query runs the 1C query language (ВЫБРАТЬ ...); it reads only. References come
back as {"type", "id", "text"} and go back in as parameters in the same shape;
a date parameter is {"type": "Date", "id": "2026-11-14T00:00:00"}, a list is a
JSON array (for В (&Param)). A ValueStorage column comes back opened: its
content as JSON, text, or XML; binary data that is not text as base64.

metadata lists objects of one kind, describe shows the attributes,
dimensions, resources and tabular sections of one. The write tool exists only
when the server was started with --write; the 1C user's rights still apply to
it.`

// MetadataRequest is the input of the metadata tool.
type MetadataRequest struct {
	Kind     string `json:"kind" jsonschema:"Catalogs, Documents, AccumulationRegisters, InformationRegisters, Enums, CommonModules, DataProcessors, Reports, Constants, EventSubscriptions, ScheduledJobs, HTTPServices, ... (or Справочники, Документы, ...)"`
	Contains string `json:"contains,omitempty" jsonschema:"keep only objects whose name or synonym contains this, case-insensitive"`
}

// MetadataResult is the output of the metadata tool.
type MetadataResult struct {
	Items []data.MetaItem `json:"items"`
}

// DescribeRequest is the input of the describe tool.
type DescribeRequest struct {
	FullName string `json:"full_name" jsonschema:"Справочник.Name, Документ.Name, РегистрНакопления.Name (or the English Catalog.Name ...)"`
}

// New builds the server over base b.
func New(b Base, o Options) *mcp.Server {
	if o.Limit <= 0 {
		o.Limit = DefaultLimit
	}
	log := o.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: o.Name, Version: o.Version},
		&mcp.ServerOptions{Instructions: instructions})
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true}

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "info",
		Description: "The configuration, its version and compatibility mode, the platform and the 1C user.",
		Annotations: ro,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, *data.Info, error) {
		out, err := b.Info(ctx)
		if out != nil {
			out.Write = o.Write
		}
		return nil, out, err
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "query",
		Description: "Run a query in the 1C query language and return its rows.",
		Annotations: ro,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in data.QueryRequest) (
		*mcp.CallToolResult, *data.QueryResult, error,
	) {
		if in.Limit <= 0 {
			in.Limit = o.Limit
		}
		in.Limit = min(in.Limit, MaxLimit)
		log.Info("query", "text", firstLine(in.Text), "limit", in.Limit)
		out, err := b.Query(ctx, in)
		return nil, out, err
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "metadata",
		Description: "List the metadata objects of one kind, optionally only those whose name or synonym contains a string.",
		Annotations: ro,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in MetadataRequest) (
		*mcp.CallToolResult, *MetadataResult, error,
	) {
		items, err := b.Metadata(ctx, in.Kind, in.Contains)
		if err != nil {
			return nil, nil, err
		}
		return nil, &MetadataResult{Items: items}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "describe",
		Description: "Describe one metadata object: attributes, dimensions, resources, tabular sections and their types.",
		Annotations: ro,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in DescribeRequest) (
		*mcp.CallToolResult, *data.MetaObject, error,
	) {
		out, err := b.Describe(ctx, in.FullName)
		return nil, out, err
	})

	if o.Write {
		destructive := true
		mcp.AddTool(srv, &mcp.Tool{
			Name: "write",
			Description: "Change an object (ref) or create one (create): set attributes, replace tabular sections, " +
				"then write, post or unpost it, optionally set the deletion mark. The 1C user's rights apply.",
			Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive},
		}, func(ctx context.Context, _ *mcp.CallToolRequest, in data.WriteRequest) (
			*mcp.CallToolResult, *data.WriteResult, error,
		) {
			req, _ := json.Marshal(in)
			log.Info("write", "request", string(req))
			out, err := b.Write(ctx, in)
			return nil, out, err
		})
	}
	return srv
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return s[:i] + " ..."
	}
	return s
}
