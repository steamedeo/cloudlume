package settings

import (
	"errors"
	"reflect"
	"testing"
)

func TestDefaultScansOnlyUSEast1(t *testing.T) {
	if got := Default().Regions; !reflect.DeepEqual(got, []string{"us-east-1"}) {
		t.Fatalf("default regions = %v, want [us-east-1]", got)
	}
}

func TestNormalizedDedupesAndSorts(t *testing.T) {
	s := Settings{Regions: []string{"eu-west-1", "", "us-east-1", "eu-west-1"}}.Normalized()
	want := []string{"eu-west-1", "us-east-1"}
	if !reflect.DeepEqual(s.Regions, want) {
		t.Fatalf("normalized regions = %v, want %v", s.Regions, want)
	}
}

func TestValidateRejectsEmptyRegions(t *testing.T) {
	if err := (Settings{}).Validate(); !errors.Is(err, ErrNoRegions) {
		t.Fatalf("Validate() = %v, want ErrNoRegions", err)
	}
	if err := Default().Validate(); err != nil {
		t.Fatalf("Validate(default) = %v, want nil", err)
	}
}

func TestEqualIgnoresOrder(t *testing.T) {
	a := Settings{Regions: []string{"us-east-1", "eu-west-1"}}
	b := Settings{Regions: []string{"eu-west-1", "us-east-1"}}
	if !a.Equal(b) {
		t.Fatal("expected settings with the same regions in different order to be equal")
	}
	if a.Equal(Default()) {
		t.Fatal("expected different region sets to be unequal")
	}
}
