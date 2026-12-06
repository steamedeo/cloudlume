package aws

import (
	"reflect"
	"testing"

	"github.com/steamedeo/cloudlume/internal/config"
)

func TestRegionsForDefaultsToUSEast1(t *testing.T) {
	p := New(config.Default())
	if got := p.regionsFor("any"); !reflect.DeepEqual(got, []string{"us-east-1"}) {
		t.Fatalf("regionsFor = %v, want [us-east-1]", got)
	}
}

func TestRegionsForUsesSelectedRegions(t *testing.T) {
	p := New(config.Default())
	p.SetRegions([]string{"eu-west-1", "us-west-2"})
	if got := p.regionsFor("any"); !reflect.DeepEqual(got, []string{"eu-west-1", "us-west-2"}) {
		t.Fatalf("regionsFor = %v, want selected regions", got)
	}
}

func TestRegionsForPrefersProfileOverride(t *testing.T) {
	cfg := config.Default()
	cfg.Regions = map[string][]string{"work-prod": {"ap-southeast-2"}}
	p := New(cfg)
	p.SetRegions([]string{"eu-west-1"})

	if got := p.regionsFor("work-prod"); !reflect.DeepEqual(got, []string{"ap-southeast-2"}) {
		t.Fatalf("override profile regionsFor = %v, want [ap-southeast-2]", got)
	}
	if got := p.regionsFor("other"); !reflect.DeepEqual(got, []string{"eu-west-1"}) {
		t.Fatalf("other profile regionsFor = %v, want [eu-west-1]", got)
	}
}

func TestRegionCatalogHasUniqueCodesIncludingDefault(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range New(config.Default()).AvailableRegions() {
		if r.Code == "" || r.Name == "" {
			t.Fatalf("region entry missing code or name: %+v", r)
		}
		if seen[r.Code] {
			t.Fatalf("duplicate region code %q", r.Code)
		}
		seen[r.Code] = true
	}
	if !seen["us-east-1"] {
		t.Fatal("catalog must include the default region us-east-1")
	}
}
