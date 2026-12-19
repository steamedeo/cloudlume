package model

import "sort"

// Severity ranks a Problem.
type Severity int

const (
	SeverityWarn     Severity = iota // worth a look
	SeverityCritical                 // broken now
)

// Problem is something wrong with a resource. Providers report only what
// is likely to need attention: a state that is often deliberate (a
// stopped instance) is not a problem.
type Problem struct {
	Severity Severity
	// Key is the resource's Key, or "" when the problem belongs to
	// something that is not a scanned resource.
	Key string
	// Subject names what is affected, and Type says what it is.
	Subject string
	Type    string
	Account string
	Region  string
	Text    string // "38 errors (12%) in the last hour"
	// Weight orders problems of equal severity, highest first, such as an
	// error rate.
	Weight float64
}

// NewProblem reports a problem with r.
func NewProblem(r Resource, sev Severity, text string) Problem {
	return Problem{
		Severity: sev, Key: r.Key(), Subject: r.Name, Type: r.Type,
		Account: r.Account, Region: r.Region, Text: text,
	}
}

// SortProblems orders ps worst first, then by weight, then by name.
func SortProblems(ps []Problem) {
	sort.SliceStable(ps, func(i, j int) bool {
		a, b := ps[i], ps[j]
		switch {
		case a.Severity != b.Severity:
			return a.Severity > b.Severity
		case a.Weight != b.Weight:
			return a.Weight > b.Weight
		case a.Subject != b.Subject:
			return a.Subject < b.Subject
		}
		return a.Text < b.Text
	})
}
