package aws

import (
	"context"
	"strconv"
	"strings"
	"sync"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	"github.com/aws/aws-sdk-go-v2/service/ecs/types"

	"github.com/steamedeo/cloudlume/internal/model"
)

// fetchECS lists ECS clusters and their services. Each service links to
// its cluster, the target groups that route to it, its network and the
// IAM roles of its task definition.
func fetchECS(ctx context.Context, s scope) ([]model.Resource, error) {
	client := ecs.NewFromConfig(s.cfg)

	var clusterARNs []string
	p := ecs.NewListClustersPaginator(client, &ecs.ListClustersInput{})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		clusterARNs = append(clusterARNs, page.ClusterArns...)
	}

	var resources []model.Resource
	for _, chunk := range chunks(clusterARNs, 100) {
		out, err := client.DescribeClusters(ctx, &ecs.DescribeClustersInput{
			Clusters: chunk,
			Include:  []types.ClusterField{types.ClusterFieldTags},
		})
		if err != nil {
			return resources, err
		}
		for _, c := range out.Clusters {
			resources = append(resources, clusterToResource(s, c))
		}
	}

	taskDefs := &taskDefCache{client: client, defs: map[string]*types.TaskDefinition{}}
	var mu sync.Mutex
	var firstErr error
	forEach(clusterARNs, 4, func(cluster string) {
		services, err := clusterServices(ctx, s, client, cluster, taskDefs)
		mu.Lock()
		defer mu.Unlock()
		resources = append(resources, services...)
		if err != nil && firstErr == nil {
			firstErr = err
		}
	})
	return resources, firstErr
}

func clusterToResource(s scope, c types.Cluster) model.Resource {
	r := s.resource(model.CategoryContainers, "ecs-cluster", awssdk.ToString(c.ClusterName), "")
	r.ARN = awssdk.ToString(c.ClusterArn)
	r.Status = strings.ToLower(awssdk.ToString(c.Status))
	r.Health = model.HealthOK
	if r.Status != "active" {
		r.Health = model.HealthWarn
	}
	r.Tags = ecsTags(c.Tags)
	r.Details = []model.Detail{
		{Label: "Services", Value: strconv.Itoa(int(c.ActiveServicesCount))},
		{Label: "Running Tasks", Value: strconv.Itoa(int(c.RunningTasksCount))},
		{Label: "Pending Tasks", Value: strconv.Itoa(int(c.PendingTasksCount))},
		{Label: "Container Instances", Value: strconv.Itoa(int(c.RegisteredContainerInstancesCount))},
		{Label: "Capacity Providers", Value: strings.Join(c.CapacityProviders, ", ")},
	}
	return r
}

func clusterServices(ctx context.Context, s scope, client *ecs.Client, cluster string, taskDefs *taskDefCache) ([]model.Resource, error) {
	var arns []string
	p := ecs.NewListServicesPaginator(client, &ecs.ListServicesInput{Cluster: awssdk.String(cluster)})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		arns = append(arns, page.ServiceArns...)
	}

	var resources []model.Resource
	for _, chunk := range chunks(arns, 10) {
		out, err := client.DescribeServices(ctx, &ecs.DescribeServicesInput{
			Cluster:  awssdk.String(cluster),
			Services: chunk,
			Include:  []types.ServiceField{types.ServiceFieldTags},
		})
		if err != nil {
			return resources, err
		}
		for _, svc := range out.Services {
			resources = append(resources, serviceToResource(ctx, s, svc, taskDefs))
		}
	}
	return resources, nil
}

func serviceToResource(ctx context.Context, s scope, svc types.Service, taskDefs *taskDefCache) model.Resource {
	r := s.resource(model.CategoryContainers, "ecs-service", awssdk.ToString(svc.ServiceName), "")
	r.ARN = awssdk.ToString(svc.ServiceArn)
	r.Tags = ecsTags(svc.Tags)
	r.Status = strings.ToLower(awssdk.ToString(svc.Status))

	desired, running, pending := svc.DesiredCount, svc.RunningCount, svc.PendingCount
	switch {
	case r.Status != "active":
		r.Health = model.HealthWarn
	case desired > 0 && running == 0:
		r.Status, r.Health = "no tasks running", model.HealthDown
	case running < desired:
		r.Status, r.Health = strconv.Itoa(int(running))+"/"+strconv.Itoa(int(desired))+" running", model.HealthWarn
	default:
		r.Health = model.HealthOK
	}

	launch := string(svc.LaunchType)
	if launch == "" && len(svc.CapacityProviderStrategy) > 0 {
		launch = awssdk.ToString(svc.CapacityProviderStrategy[0].CapacityProvider)
	}
	taskDef := awssdk.ToString(svc.TaskDefinition)
	r.Details = []model.Detail{
		{Label: "Desired Tasks", Value: strconv.Itoa(int(desired))},
		{Label: "Running Tasks", Value: strconv.Itoa(int(running))},
		{Label: "Pending Tasks", Value: strconv.Itoa(int(pending))},
		{Label: "Launch Type", Value: launch},
		{Label: "Task Definition", Value: lastSegment(taskDef)},
		{Label: "Created", Value: formatTime(svc.CreatedAt)},
	}

	relTo(&r.Relations, model.RelRunsIn, awssdk.ToString(svc.ClusterArn), "")
	for _, lb := range svc.LoadBalancers {
		via := awssdk.ToString(lb.ContainerName)
		if lb.ContainerPort != nil {
			via += ":" + strconv.Itoa(int(*lb.ContainerPort))
		}
		relFrom(&r.Relations, model.RelRoutesTo, awssdk.ToString(lb.TargetGroupArn), via)
	}
	if nc := svc.NetworkConfiguration; nc != nil && nc.AwsvpcConfiguration != nil {
		for _, sn := range nc.AwsvpcConfiguration.Subnets {
			relTo(&r.Relations, model.RelInNetwork, subnetARN(s, sn), "subnet")
		}
		for _, sg := range nc.AwsvpcConfiguration.SecurityGroups {
			relTo(&r.Relations, model.RelSecuredBy, sgARN(s, sg), "")
		}
	}
	relTo(&r.Relations, model.RelUsesRole, awssdk.ToString(svc.RoleArn), "service role")

	if td := taskDefs.get(ctx, taskDef); td != nil {
		relTo(&r.Relations, model.RelUsesRole, awssdk.ToString(td.TaskRoleArn), "task role")
		relTo(&r.Relations, model.RelUsesRole, awssdk.ToString(td.ExecutionRoleArn), "execution role")
		var images []string
		for _, c := range td.ContainerDefinitions {
			images = append(images, awssdk.ToString(c.Image))
		}
		r.Details = append(r.Details,
			model.Detail{Label: "CPU / Memory", Value: awssdk.ToString(td.Cpu) + " / " + awssdk.ToString(td.Memory)},
			model.Detail{Label: "Images", Value: strings.Join(images, ", ")},
		)
	}
	return r
}

// taskDefCache fetches each task definition once: services commonly
// share one, and every lookup is an API call.
type taskDefCache struct {
	client *ecs.Client
	mu     sync.Mutex
	defs   map[string]*types.TaskDefinition
}

func (c *taskDefCache) get(ctx context.Context, arn string) *types.TaskDefinition {
	if arn == "" {
		return nil
	}
	c.mu.Lock()
	td, ok := c.defs[arn]
	c.mu.Unlock()
	if ok {
		return td
	}
	out, err := c.client.DescribeTaskDefinition(ctx, &ecs.DescribeTaskDefinitionInput{TaskDefinition: awssdk.String(arn)})
	if err == nil {
		td = out.TaskDefinition
	}
	c.mu.Lock()
	c.defs[arn] = td
	c.mu.Unlock()
	return td
}

func ecsTags(tags []types.Tag) map[string]string {
	if len(tags) == 0 {
		return nil
	}
	m := make(map[string]string, len(tags))
	for _, t := range tags {
		m[awssdk.ToString(t.Key)] = awssdk.ToString(t.Value)
	}
	return m
}

func chunks(items []string, n int) [][]string {
	var out [][]string
	for len(items) > n {
		out = append(out, items[:n])
		items = items[n:]
	}
	if len(items) > 0 {
		out = append(out, items)
	}
	return out
}
