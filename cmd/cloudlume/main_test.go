package main

import (
	"strings"
	"testing"

	"github.com/steamedeo/cloudlume/internal/tui"
)

func TestCommand(t *testing.T) {
	for _, tc := range []struct {
		args        []string
		code        int
		out, errOut string
	}{
		{[]string{"version"}, 0, "cloudlume " + tui.Version + "\n", ""},
		{[]string{"--version"}, 0, "cloudlume " + tui.Version + "\n", ""},
		{[]string{"-h"}, 0, helpText, ""},
		{[]string{"scan", "now"}, 2, "", `unknown command "scan now"`},
	} {
		var out, errOut strings.Builder
		code := command(tc.args, &out, &errOut)
		if code != tc.code || out.String() != tc.out || !strings.Contains(errOut.String(), tc.errOut) {
			t.Errorf("%v: code %d, out %q, err %q", tc.args, code, out.String(), errOut.String())
		}
	}
}
