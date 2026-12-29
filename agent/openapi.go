// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"net/http"
	"regexp"
	"strings"
)

var pathParam = regexp.MustCompile(`\{(\w+)\}`)

// openapi describes the API from the route table itself: the addresses,
// their parameters and the right each takes.
func (s *Server) openapi(w http.ResponseWriter, _ *http.Request, _ *User) error {
	paths := map[string]map[string]any{}
	for _, rt := range s.routes() {
		op := map[string]any{"summary": rt.summary, "responses": map[string]any{
			"200":     map[string]any{"description": "успех"},
			"default": map[string]any{"description": "ошибка: {\"error\": {code, exit_code, message}}"},
		}}
		switch rt.scope {
		case "-":
			op["security"] = []any{}
		case "":
			op["description"] = "любой ключ"
		default:
			op["description"] = "право " + rt.scope
		}
		var params []any
		for _, m := range pathParam.FindAllStringSubmatch(rt.path, -1) {
			params = append(params, map[string]any{
				"name": m[1], "in": "path", "required": true,
				"schema": map[string]string{"type": "string"},
			})
		}
		if params != nil {
			op["parameters"] = params
		}
		if paths[rt.path] == nil {
			paths[rt.path] = map[string]any{}
		}
		paths[rt.path][strings.ToLower(rt.method)] = op
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"openapi": "3.1.0",
		"info":    map[string]string{"title": "one agent", "version": s.version},
		"components": map[string]any{"securitySchemes": map[string]any{
			"key": map[string]string{"type": "http", "scheme": "bearer", "description": "one_k1_..."},
		}},
		"security": []any{map[string][]string{"key": {}}},
		"paths":    paths,
	})
	return nil
}
