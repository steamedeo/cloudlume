package links

import (
	"errors"
	"testing"

	"github.com/steamedeo/cloudlume/internal/model"
)

func TestValidate(t *testing.T) {
	if err := Validate(model.Edge{From: "a", To: "b", Kind: model.RelReads}); err != nil {
		t.Fatalf("valid edge rejected: %v", err)
	}
	if err := Validate(model.Edge{From: "a", Kind: model.RelReads}); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("missing target: %v", err)
	}
	if err := Validate(model.Edge{From: "a", To: "a", Kind: model.RelReads}); !errors.Is(err, ErrSelf) {
		t.Fatalf("self link: %v", err)
	}
	if err := Validate(model.Edge{From: "a", To: "b", Kind: "nonsense"}); err == nil {
		t.Fatal("unknown kind should be rejected")
	}
}

func TestDefaultKindIsAlwaysSelectable(t *testing.T) {
	for _, c := range append([]model.Category{model.CategoryUnknown}, model.AllCategories...) {
		if err := Validate(model.Edge{From: "a", To: "b", Kind: DefaultKind(c)}); err != nil {
			t.Errorf("DefaultKind(%s): %v", c, err)
		}
	}
}
