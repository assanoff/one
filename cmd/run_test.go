// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"slices"
	"testing"
)

func TestRunArgs(t *testing.T) {
	for _, tc := range []struct {
		o    runOpts
		epf  string
		want []string
	}{
		{runOpts{command: "А;Б"}, "", []string{"/AllowExecuteScheduledJobs", "-Off", "/C", "А;Б"}},
		{runOpts{jobs: true, thick: true}, `C:\x.epf`, []string{"/RunModeOrdinaryApplication", "/Execute", `C:\x.epf`}},
		{runOpts{command: "П", jobs: true}, `C:\x.epf`, []string{"/C", "П", "/Execute", `C:\x.epf`}},
	} {
		if got := tc.o.args(tc.epf); !slices.Equal(got, tc.want) {
			t.Errorf("%+v args = %q, want %q", tc.o, got, tc.want)
		}
	}
}
