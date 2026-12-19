// Package links defines the relations a user adds by hand, for
// dependencies that no resource's configuration shows (a function reading
// a table, an instance calling an API). It is storage-agnostic: Repository
// is implemented by internal/store (SQLite), and nothing else knows how
// links are persisted, so another backend only has to implement it.
package links

import (
	"context"
	"errors"
	"fmt"

	"github.com/steamedeo/cloudlume/internal/model"
)

// Kinds are the relation kinds a user can choose from, in display order.
var Kinds = []model.RelationKind{
	model.RelReadsWrites, model.RelReads, model.RelWrites, model.RelInvokes, model.RelUnclassified,
}

// DefaultKind is the most likely kind for a link pointing at a resource of
// the given category.
func DefaultKind(target model.Category) model.RelationKind {
	switch target {
	case model.CategoryDatabase, model.CategoryStorage:
		return model.RelReadsWrites
	case model.CategoryIntegration:
		return model.RelWrites
	case model.CategoryLambda, model.CategoryEC2, model.CategoryContainers, model.CategoryNetwork:
		return model.RelInvokes
	}
	return model.RelUnclassified
}

// Errors returned by Validate.
var (
	ErrIncomplete = errors.New("a relation needs a source and a target")
	ErrSelf       = errors.New("a resource cannot be related to itself")
)

// Validate reports whether e can be saved.
func Validate(e model.Edge) error {
	if e.From == "" || e.To == "" {
		return ErrIncomplete
	}
	if e.From == e.To {
		return ErrSelf
	}
	for _, k := range Kinds {
		if e.Kind == k {
			return nil
		}
	}
	return fmt.Errorf("unknown relation kind %q", e.Kind)
}

// Repository persists manual links. An edge is identified by its whole
// value, so implementations need no ids of their own.
type Repository interface {
	// List returns every saved link, oldest first.
	List(ctx context.Context) ([]model.Edge, error)
	// Add saves all of edges or none. Links already saved are left alone.
	Add(ctx context.Context, edges ...model.Edge) error
	// Delete removes a link; deleting one that is not there is not an error.
	Delete(ctx context.Context, edge model.Edge) error
}
