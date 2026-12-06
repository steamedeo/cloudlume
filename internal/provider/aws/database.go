package aws

import (
	"context"
	"strconv"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/elasticache"
	ectypes "github.com/aws/aws-sdk-go-v2/service/elasticache/types"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	"github.com/aws/aws-sdk-go-v2/service/rds/types"

	"github.com/steamedeo/cloudlume/internal/model"
)

func fetchDatabases(ctx context.Context, s scope) ([]model.Resource, error) {
	client := rds.NewFromConfig(s.cfg)

	var resources []model.Resource
	paginator := rds.NewDescribeDBInstancesPaginator(client, &rds.DescribeDBInstancesInput{})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return resources, err
		}
		for _, db := range page.DBInstances {
			resources = append(resources, dbInstanceToResource(s, db))
		}
	}
	return resources, nil
}

func dbInstanceToResource(s scope, db types.DBInstance) model.Resource {
	id := awssdk.ToString(db.DBInstanceIdentifier)
	r := s.resource(model.CategoryDatabase, "rds-instance", id, "")
	r.ARN = awssdk.ToString(db.DBInstanceArn)
	r.Status = awssdk.ToString(db.DBInstanceStatus)

	r.Health = model.HealthUnknown
	switch r.Status {
	case "available":
		r.Health = model.HealthOK
	case "creating", "modifying", "backing-up", "starting", "stopping", "upgrading":
		r.Health = model.HealthWarn
	case "stopped", "failed", "deleting", "incompatible-restore":
		r.Health = model.HealthDown
	}

	if len(db.TagList) > 0 {
		r.Tags = map[string]string{}
		for _, t := range db.TagList {
			r.Tags[awssdk.ToString(t.Key)] = awssdk.ToString(t.Value)
		}
	}

	storage := ""
	if db.AllocatedStorage != nil {
		storage = strconv.Itoa(int(*db.AllocatedStorage)) + " GiB"
	}
	if awssdk.ToBool(db.PubliclyAccessible) {
		r.Exposure = "publicly accessible database"
	}
	endpoint := ""
	if db.Endpoint != nil {
		endpoint = awssdk.ToString(db.Endpoint.Address)
		r.Aliases = append(r.Aliases, endpoint)
	}

	r.Details = []model.Detail{
		{Label: "Engine", Value: awssdk.ToString(db.Engine) + " " + awssdk.ToString(db.EngineVersion)},
		{Label: "Instance Class", Value: awssdk.ToString(db.DBInstanceClass)},
		{Label: "Multi-AZ", Value: yesNo(awssdk.ToBool(db.MultiAZ))},
		{Label: "Storage", Value: storage},
		{Label: "Endpoint", Value: endpoint},
		{Label: "Cluster", Value: awssdk.ToString(db.DBClusterIdentifier)},
		{Label: "Publicly Accessible", Value: yesNo(awssdk.ToBool(db.PubliclyAccessible))},
	}

	if db.DBSubnetGroup != nil {
		relTo(&r.Relations, model.RelInNetwork, vpcARN(s, awssdk.ToString(db.DBSubnetGroup.VpcId)), "subnet group")
	}
	for _, sg := range db.VpcSecurityGroups {
		relTo(&r.Relations, model.RelSecuredBy, sgARN(s, awssdk.ToString(sg.VpcSecurityGroupId)), "")
	}
	return r
}

// fetchElastiCache lists cache clusters. Applications connect through a
// replication group's endpoints rather than a node's, so those are added
// as aliases of every member cluster.
func fetchElastiCache(ctx context.Context, s scope) ([]model.Resource, error) {
	client := elasticache.NewFromConfig(s.cfg)

	groupEndpoints := map[string][]string{} // cluster id → replication group endpoints
	groups := elasticache.NewDescribeReplicationGroupsPaginator(client, &elasticache.DescribeReplicationGroupsInput{})
	for groups.HasMorePages() {
		page, err := groups.NextPage(ctx)
		if err != nil {
			break // clusters are still worth listing without group endpoints
		}
		for _, g := range page.ReplicationGroups {
			var eps []string
			if g.ConfigurationEndpoint != nil {
				eps = append(eps, awssdk.ToString(g.ConfigurationEndpoint.Address))
			}
			for _, ng := range g.NodeGroups {
				if ng.PrimaryEndpoint != nil {
					eps = append(eps, awssdk.ToString(ng.PrimaryEndpoint.Address))
				}
				if ng.ReaderEndpoint != nil {
					eps = append(eps, awssdk.ToString(ng.ReaderEndpoint.Address))
				}
			}
			for _, member := range g.MemberClusters {
				groupEndpoints[member] = append(groupEndpoints[member], eps...)
			}
		}
	}

	var resources []model.Resource
	p := elasticache.NewDescribeCacheClustersPaginator(client, &elasticache.DescribeCacheClustersInput{
		ShowCacheNodeInfo: awssdk.Bool(true),
	})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return resources, err
		}
		for _, c := range page.CacheClusters {
			resources = append(resources, cacheClusterToResource(s, c, groupEndpoints))
		}
	}
	return resources, nil
}

func cacheClusterToResource(s scope, c ectypes.CacheCluster, groupEndpoints map[string][]string) model.Resource {
	id := awssdk.ToString(c.CacheClusterId)
	r := s.resource(model.CategoryDatabase, "elasticache-cluster", id, "")
	r.ARN = awssdk.ToString(c.ARN)
	r.Status = awssdk.ToString(c.CacheClusterStatus)
	switch r.Status {
	case "available":
		r.Health = model.HealthOK
	case "creating", "modifying", "rebooting cluster nodes", "snapshotting":
		r.Health = model.HealthWarn
	default:
		r.Health = model.HealthDown
	}

	if c.ConfigurationEndpoint != nil {
		r.Aliases = append(r.Aliases, awssdk.ToString(c.ConfigurationEndpoint.Address))
	}
	for _, n := range c.CacheNodes {
		if n.Endpoint != nil {
			r.Aliases = append(r.Aliases, awssdk.ToString(n.Endpoint.Address))
		}
	}
	r.Aliases = append(r.Aliases, groupEndpoints[id]...)

	r.Details = []model.Detail{
		{Label: "Engine", Value: awssdk.ToString(c.Engine) + " " + awssdk.ToString(c.EngineVersion)},
		{Label: "Node Type", Value: awssdk.ToString(c.CacheNodeType)},
		{Label: "Nodes", Value: strconv.Itoa(int(awssdk.ToInt32(c.NumCacheNodes)))},
		{Label: "Replication Group", Value: awssdk.ToString(c.ReplicationGroupId)},
		{Label: "Availability Zone", Value: awssdk.ToString(c.PreferredAvailabilityZone)},
	}
	for _, sg := range c.SecurityGroups {
		relTo(&r.Relations, model.RelSecuredBy, sgARN(s, awssdk.ToString(sg.SecurityGroupId)), "")
	}
	return r
}
