package aws

import (
	"context"
	"strconv"
	"strings"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/steamedeo/cloudlume/internal/model"
)

func fetchEC2(ctx context.Context, s scope) ([]model.Resource, error) {
	client := ec2.NewFromConfig(s.cfg)

	var resources []model.Resource
	paginator := ec2.NewDescribeInstancesPaginator(client, &ec2.DescribeInstancesInput{})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return resources, err
		}
		for _, reservation := range page.Reservations {
			for _, inst := range reservation.Instances {
				resources = append(resources, instanceToResource(s, inst))
			}
		}
	}
	return resources, nil
}

func instanceToResource(s scope, inst types.Instance) model.Resource {
	id := awssdk.ToString(inst.InstanceId)
	r := s.resource(model.CategoryEC2, "ec2-instance", id, "")
	r.ARN = s.regionalARN("ec2", "instance/"+id)
	r.Tags = ec2Tags(inst.Tags)
	if n := r.Tags["Name"]; n != "" {
		r.Name = n
	}

	r.Health = model.HealthUnknown
	if inst.State != nil {
		r.Status = string(inst.State.Name)
		switch inst.State.Name {
		case types.InstanceStateNameRunning:
			r.Health = model.HealthOK
		case types.InstanceStateNamePending, types.InstanceStateNameStopping, types.InstanceStateNameShuttingDown:
			r.Health = model.HealthWarn
		case types.InstanceStateNameStopped, types.InstanceStateNameTerminated:
			r.Health = model.HealthDown
		}
	}

	az := ""
	if inst.Placement != nil {
		az = awssdk.ToString(inst.Placement.AvailabilityZone)
	}
	if ip := awssdk.ToString(inst.PublicIpAddress); ip != "" {
		r.Exposure = "public IP " + ip
	}

	r.Details = []model.Detail{
		{Label: "Instance Type", Value: string(inst.InstanceType)},
		{Label: "Availability Zone", Value: az},
		{Label: "Public IP", Value: awssdk.ToString(inst.PublicIpAddress)},
		{Label: "Private IP", Value: awssdk.ToString(inst.PrivateIpAddress)},
		{Label: "VPC", Value: awssdk.ToString(inst.VpcId)},
		{Label: "AMI", Value: awssdk.ToString(inst.ImageId)},
		{Label: "Launched", Value: formatTime(inst.LaunchTime)},
	}

	// Load balancer targets and DNS records point at instances by IP or
	// hostname, so those resolve back to the instance.
	for _, a := range []*string{inst.PrivateIpAddress, inst.PublicIpAddress, inst.PrivateDnsName, inst.PublicDnsName} {
		if v := awssdk.ToString(a); v != "" {
			r.Aliases = append(r.Aliases, v)
		}
	}

	relTo(&r.Relations, model.RelInNetwork, subnetARN(s, awssdk.ToString(inst.SubnetId)), "subnet")
	for _, sg := range inst.SecurityGroups {
		relTo(&r.Relations, model.RelSecuredBy, sgARN(s, awssdk.ToString(sg.GroupId)), "")
	}
	if inst.IamInstanceProfile != nil {
		// Resolves to the role: IAM roles carry their instance profile
		// ARNs as aliases.
		relTo(&r.Relations, model.RelUsesRole, awssdk.ToString(inst.IamInstanceProfile.Arn), "instance profile")
	}
	return r
}

// fetchVPCs lists VPCs, subnets and security groups: what network a
// resource sits in, and which groups may talk to which.
func fetchVPCs(ctx context.Context, s scope) ([]model.Resource, error) {
	client := ec2.NewFromConfig(s.cfg)
	var resources []model.Resource

	vpcs := ec2.NewDescribeVpcsPaginator(client, &ec2.DescribeVpcsInput{})
	for vpcs.HasMorePages() {
		page, err := vpcs.NextPage(ctx)
		if err != nil {
			return resources, err
		}
		for _, v := range page.Vpcs {
			id := awssdk.ToString(v.VpcId)
			r := s.resource(model.CategoryNetwork, "vpc", id, "")
			r.ARN = vpcARN(s, id)
			r.Tags = ec2Tags(v.Tags)
			r.Status = string(v.State)
			r.Health = model.HealthOK
			r.Details = []model.Detail{
				{Label: "CIDR", Value: awssdk.ToString(v.CidrBlock)},
				{Label: "Default", Value: yesNo(awssdk.ToBool(v.IsDefault))},
			}
			resources = append(resources, r)
		}
	}

	subnets := ec2.NewDescribeSubnetsPaginator(client, &ec2.DescribeSubnetsInput{})
	for subnets.HasMorePages() {
		page, err := subnets.NextPage(ctx)
		if err != nil {
			return resources, err
		}
		for _, sn := range page.Subnets {
			id := awssdk.ToString(sn.SubnetId)
			r := s.resource(model.CategoryNetwork, "subnet", id, "")
			r.ARN = awssdk.ToString(sn.SubnetArn)
			r.Tags = ec2Tags(sn.Tags)
			r.Status = string(sn.State)
			r.Health = model.HealthOK
			r.Details = []model.Detail{
				{Label: "CIDR", Value: awssdk.ToString(sn.CidrBlock)},
				{Label: "Availability Zone", Value: awssdk.ToString(sn.AvailabilityZone)},
				{Label: "Public IPs", Value: yesNo(awssdk.ToBool(sn.MapPublicIpOnLaunch))},
				{Label: "Free IPs", Value: strconv.Itoa(int(awssdk.ToInt32(sn.AvailableIpAddressCount)))},
			}
			relTo(&r.Relations, model.RelInNetwork, vpcARN(s, awssdk.ToString(sn.VpcId)), "")
			resources = append(resources, r)
		}
	}

	sgs := ec2.NewDescribeSecurityGroupsPaginator(client, &ec2.DescribeSecurityGroupsInput{})
	for sgs.HasMorePages() {
		page, err := sgs.NextPage(ctx)
		if err != nil {
			return resources, err
		}
		for _, g := range page.SecurityGroups {
			resources = append(resources, securityGroupToResource(s, g))
		}
	}
	return resources, nil
}

func securityGroupToResource(s scope, g types.SecurityGroup) model.Resource {
	id := awssdk.ToString(g.GroupId)
	r := s.resource(model.CategoryNetwork, "security-group", id, awssdk.ToString(g.GroupName))
	r.ARN = sgARN(s, id)
	r.Tags = ec2Tags(g.Tags)
	r.Status = "active"
	r.Health = model.HealthOK

	var openPorts []string
	for _, p := range g.IpPermissions {
		open := false
		for _, rng := range p.IpRanges {
			if awssdk.ToString(rng.CidrIp) == "0.0.0.0/0" {
				open = true
			}
		}
		for _, rng := range p.Ipv6Ranges {
			if awssdk.ToString(rng.CidrIpv6) == "::/0" {
				open = true
			}
		}
		if open {
			openPorts = append(openPorts, portRange(p))
		}
		for _, pair := range p.UserIdGroupPairs {
			relTo(&r.Relations, model.RelAllowsFrom, sgARN(s, awssdk.ToString(pair.GroupId)), portRange(p))
		}
	}
	r.Details = []model.Detail{
		{Label: "Description", Value: awssdk.ToString(g.Description)},
		{Label: "Inbound Rules", Value: strconv.Itoa(len(g.IpPermissions))},
		{Label: "Outbound Rules", Value: strconv.Itoa(len(g.IpPermissionsEgress))},
		{Label: "Open to Internet", Value: yesNo(len(openPorts) > 0)},
	}
	if len(openPorts) > 0 {
		r.Exposure = "inbound open to the internet: " + strings.Join(openPorts, ", ")
	}
	relTo(&r.Relations, model.RelInNetwork, vpcARN(s, awssdk.ToString(g.VpcId)), "")
	return r
}

func portRange(p types.IpPermission) string {
	proto := awssdk.ToString(p.IpProtocol)
	if proto == "-1" {
		return "all traffic"
	}
	from, to := awssdk.ToInt32(p.FromPort), awssdk.ToInt32(p.ToPort)
	if from == to {
		return proto + "/" + strconv.Itoa(int(from))
	}
	return proto + "/" + strconv.Itoa(int(from)) + "-" + strconv.Itoa(int(to))
}

func ec2Tags(tags []types.Tag) map[string]string {
	if len(tags) == 0 {
		return nil
	}
	m := make(map[string]string, len(tags))
	for _, t := range tags {
		m[awssdk.ToString(t.Key)] = awssdk.ToString(t.Value)
	}
	return m
}

// ARNs for EC2 networking objects, built from ids because most APIs that
// reference them (Lambda, RDS, ECS, ELB) return only the id.

func vpcARN(s scope, id string) string {
	if id == "" {
		return ""
	}
	return s.regionalARN("ec2", "vpc/"+id)
}

func subnetARN(s scope, id string) string {
	if id == "" {
		return ""
	}
	return s.regionalARN("ec2", "subnet/"+id)
}

func sgARN(s scope, id string) string {
	if id == "" {
		return ""
	}
	return s.regionalARN("ec2", "security-group/"+id)
}

func instanceARN(s scope, id string) string {
	if id == "" {
		return ""
	}
	return s.regionalARN("ec2", "instance/"+id)
}
