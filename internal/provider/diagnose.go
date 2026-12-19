package provider

import (
	"context"
	"sync"
	"time"

	"github.com/steamedeo/cloudlume/internal/model"
)

// Diagnoser is optionally implemented by providers that can tell what is
// wrong with an account's resources.
type Diagnoser interface {
	// KnownProblems finds problems in resources already scanned. It makes
	// no API calls. complete says the scan read every service, so that a
	// resource missing from it really does not exist.
	KnownProblems(resources []model.Resource, complete bool) []model.Problem

	// Diagnose asks the provider's monitoring service for current
	// problems. It may cost money, so it is only called when the user asks
	// to see problems. Metrics cover the last window, and how many are
	// requested is taken from budget.
	Diagnose(ctx context.Context, account model.Account, resources []model.Resource, window time.Duration, budget *Budget) Diagnosis
}

// Diagnosis is the outcome of one Diagnose call.
type Diagnosis struct {
	Problems []model.Problem
	// Metrics is how many billable metrics were requested.
	Metrics int
	// Failures say what could not be checked, and Notes what was left out
	// on purpose. With either, no problems does not mean all is well.
	Failures []string
	Notes    []string
}

// DiagnoserFor returns the diagnoser for the named provider, or nil.
func DiagnoserFor(ps []Provider, name string) Diagnoser {
	for _, p := range ps {
		if d, ok := p.(Diagnoser); ok && p.Name() == name {
			return d
		}
	}
	return nil
}

// Budget caps how many metrics one check requests across every account.
// It is safe for concurrent use.
type Budget struct {
	mu   sync.Mutex
	left int
}

// NewBudget returns a budget of n metrics.
func NewBudget(n int) *Budget { return &Budget{left: n} }

// Take reserves up to n metrics and returns how many were granted.
func (b *Budget) Take(n int) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n > b.left {
		n = b.left
	}
	b.left -= n
	return n
}
