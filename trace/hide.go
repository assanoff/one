// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package trace

import (
	"regexp"
	"strings"
)

// hidden is what stands for a secret.
const hidden = "***"

// secrets are the shapes a secret has in a text one shows, and what is left
// of it.
var secrets = []struct {
	re   *regexp.Regexp
	with string
}{
	// Pwd="..." of a connection string; quotes in a value are doubled, and in
	// a text quoted once more they have backslashes.
	{regexp.MustCompile(`(?i)(Pwd\s*=\s*)("(?:[^"]|"")*"|\\"(?:[^"\\]|\\[^"]|\\"\\")*\\"|[^;\r\n]*)`), `${1}"` + hidden + `"`},
	// /P password and /UCcode of a command line of 1cv8.
	{regexp.MustCompile(`(?i)(^|\s)(/P)\s+("[^"]*"|[^\s"]+)`), `${1}${2} ` + hidden},
	{regexp.MustCompile(`(?i)(^|\s)"/UC[^"]*"`), `${1}/UC` + hidden},
	{regexp.MustCompile(`(?i)(^|\s)/UC\S*`), `${1}/UC` + hidden},
	// The code of one base lock in a call to be repeated.
	{regexp.MustCompile(`(--code[= ])('(?:[^']|'')*'|"[^"]*"|[^\s'"]+)`), `${1}` + hidden},
	// The key of an agent, by itself and in its header.
	{regexp.MustCompile(`(?i)(Authorization["']?\s*[:=]\s*)[^\r\n]*`), `${1}` + hidden},
	{regexp.MustCompile(`(?i)\b(Bearer)\s+[^\s"']+`), `${1} ` + hidden},
	{regexp.MustCompile(`\bone_k\d+_[A-Za-z0-9_-]+`), hidden},
}

// Hide replaces the secrets in a text with ***: the password of a connection
// string and of a command line of 1cv8, the permission code, an agent's key
// and the header with it. Every error of a command goes through it (cmd.Report)
// and every call to be pasted.
func Hide(s string) string {
	for _, x := range secrets {
		s = x.re.ReplaceAllString(s, x.with)
	}
	return s
}

// HideArgs is Hide for the arguments of a program. Here a secret is found by
// its place, whatever is in it: a password may have spaces and quotes.
func HideArgs(args []string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		switch {
		case i > 0 && (strings.EqualFold(args[i-1], "/P") || args[i-1] == "--code"):
			out[i] = hidden
		case strings.HasPrefix(a, "--code="):
			out[i] = "--code=" + hidden
		case len(a) > 3 && strings.EqualFold(a[:3], "/UC"):
			out[i] = a[:3] + hidden
		default:
			out[i] = Hide(a)
		}
	}
	return out
}
