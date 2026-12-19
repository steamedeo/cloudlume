package tui

import (
	"testing"

	"github.com/steamedeo/cloudlume/internal/model"
)

func TestStatusLabel(t *testing.T) {
	for in, want := range map[string]string{
		"":                         "",
		"available":                "available",
		"ACTIVE":                   "active",
		"UPDATE_ROLLBACK_COMPLETE": "update rollback complete",
		"InProgress":               "in progress",
		"backing-up":               "backing up",
		"DLQ: 3 msgs":              "DLQ: 3 msgs",
		"1/2 running":              "1/2 running",
	} {
		if got := statusLabel(model.Resource{Status: in}); got != want {
			t.Errorf("statusLabel(%q) = %q, want %q", in, got, want)
		}
	}
	if got := statusLabel(model.Resource{Type: "dns-record", Status: "CNAME"}); got != "CNAME" {
		t.Errorf("a record type should keep its case, got %q", got)
	}
}
