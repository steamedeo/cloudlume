package tui

import (
	"strings"
	"unicode"

	"github.com/steamedeo/cloudlume/internal/model"
)

// statusLabel renders a resource's status in one style, lowercase words,
// whatever the service's own: "ACTIVE", "CREATE_COMPLETE", "InProgress"
// and "backing-up" become "active", "create complete", "in progress" and
// "backing up". The stored status stays raw, so scans still compare.
func statusLabel(r model.Resource) string {
	s := r.Status
	// A DNS record shows its type (CNAME, MX), and a status with spaces was
	// already worded by the provider package ("DLQ: 3 msgs").
	if r.Type == "dns-record" || strings.Contains(s, " ") {
		return s
	}
	var b strings.Builder
	var prev rune
	for _, c := range s {
		switch {
		case c == '_' || c == '-':
			c = ' '
		case unicode.IsUpper(c) && unicode.IsLower(prev):
			b.WriteRune(' ')
		}
		b.WriteRune(unicode.ToLower(c))
		prev = c
	}
	return b.String()
}
