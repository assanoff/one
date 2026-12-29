// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

//go:build !windows

package agent

import (
	"context"
	"errors"
)

var errNoService = errors.New("служба есть только в Windows; здесь запускайте one agent serve " +
	"под systemd или другим менеджером служб")

// Install is Windows only.
func Install(_, _, _ string) error { return errNoService }

// Uninstall is Windows only.
func Uninstall() error { return errNoService }

// ServiceState is Windows only.
func ServiceState() string { return "нет (не Windows)" }

// RunAsService is Windows only: a process here is never a Windows service.
func RunAsService(func(ctx context.Context, ready func(addr string)) error) (bool, error) {
	return false, nil
}
