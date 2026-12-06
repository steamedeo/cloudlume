package aws

import "github.com/steamedeo/cloudlume/internal/model"

// regions is the catalog of commercial AWS regions offered on the settings
// page. It is static rather than fetched via ec2:DescribeRegions so the
// settings page works offline and without an extra API call per startup.
// Opt-in regions are included. Scanning one that isn't enabled on an
// account fails for that account, and only in that region.
var regions = []model.Region{
	{Code: "us-east-1", Name: "US East (N. Virginia)"},
	{Code: "us-east-2", Name: "US East (Ohio)"},
	{Code: "us-west-1", Name: "US West (N. California)"},
	{Code: "us-west-2", Name: "US West (Oregon)"},
	{Code: "ca-central-1", Name: "Canada (Central)"},
	{Code: "ca-west-1", Name: "Canada West (Calgary)"},
	{Code: "mx-central-1", Name: "Mexico (Central)"},
	{Code: "sa-east-1", Name: "South America (São Paulo)"},
	{Code: "eu-west-1", Name: "Europe (Ireland)"},
	{Code: "eu-west-2", Name: "Europe (London)"},
	{Code: "eu-west-3", Name: "Europe (Paris)"},
	{Code: "eu-central-1", Name: "Europe (Frankfurt)"},
	{Code: "eu-central-2", Name: "Europe (Zurich)"},
	{Code: "eu-north-1", Name: "Europe (Stockholm)"},
	{Code: "eu-south-1", Name: "Europe (Milan)"},
	{Code: "eu-south-2", Name: "Europe (Spain)"},
	{Code: "ap-east-1", Name: "Asia Pacific (Hong Kong)"},
	{Code: "ap-east-2", Name: "Asia Pacific (Taipei)"},
	{Code: "ap-south-1", Name: "Asia Pacific (Mumbai)"},
	{Code: "ap-south-2", Name: "Asia Pacific (Hyderabad)"},
	{Code: "ap-northeast-1", Name: "Asia Pacific (Tokyo)"},
	{Code: "ap-northeast-2", Name: "Asia Pacific (Seoul)"},
	{Code: "ap-northeast-3", Name: "Asia Pacific (Osaka)"},
	{Code: "ap-southeast-1", Name: "Asia Pacific (Singapore)"},
	{Code: "ap-southeast-2", Name: "Asia Pacific (Sydney)"},
	{Code: "ap-southeast-3", Name: "Asia Pacific (Jakarta)"},
	{Code: "ap-southeast-4", Name: "Asia Pacific (Melbourne)"},
	{Code: "ap-southeast-5", Name: "Asia Pacific (Malaysia)"},
	{Code: "ap-southeast-7", Name: "Asia Pacific (Thailand)"},
	{Code: "me-south-1", Name: "Middle East (Bahrain)"},
	{Code: "me-central-1", Name: "Middle East (UAE)"},
	{Code: "il-central-1", Name: "Israel (Tel Aviv)"},
	{Code: "af-south-1", Name: "Africa (Cape Town)"},
}

// AvailableRegions implements provider.RegionScoped.
func (p *Provider) AvailableRegions() []model.Region {
	out := make([]model.Region, len(regions))
	copy(out, regions)
	return out
}

// SetRegions implements provider.RegionScoped.
func (p *Provider) SetRegions(codes []string) {
	selected := make([]string, len(codes))
	copy(selected, codes)

	p.mu.Lock()
	p.selectedRegions = selected
	p.mu.Unlock()
}
