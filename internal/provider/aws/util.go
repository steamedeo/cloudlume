package aws

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/resourcegroupstaggingapi"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"

	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/provider"
)

// scope is everything a fetcher needs to know about where it is reading:
// credentials for one region of one account, and enough identity to build
// ARNs for resources whose APIs do not return one.
type scope struct {
	cfg       awssdk.Config
	account   model.Account
	accountID string
	region    string // "global" for partition-wide services
	partition string
}

func newScope(cfg awssdk.Config, account model.Account, accountID, region string) scope {
	return scope{
		cfg:       cfg,
		account:   account,
		accountID: accountID,
		region:    region,
		partition: partitionFor(cfg.Region),
	}
}

// arn builds an ARN in this scope's partition and account. Pass region ""
// for services whose ARNs carry none (IAM, S3, Route 53).
func (s scope) arn(service, region, resource string) string {
	return "arn:" + s.partition + ":" + service + ":" + region + ":" + s.accountID + ":" + resource
}

// regionalARN builds an ARN in this scope's own region.
func (s scope) regionalARN(service, resource string) string {
	return s.arn(service, s.region, resource)
}

// resource starts a model.Resource with the fields every fetcher sets.
func (s scope) resource(cat model.Category, typ, id, name string) model.Resource {
	if name == "" {
		name = id
	}
	return model.Resource{
		Provider:  "aws",
		Account:   s.account.Name,
		AccountID: s.accountID,
		Region:    s.region,
		Category:  cat,
		Type:      typ,
		ID:        id,
		Name:      name,
	}
}

// fetchFunc lists one service's resources in one scope. On error it still
// returns whatever it read before failing.
type fetchFunc func(ctx context.Context, s scope) ([]model.Resource, error)

type fetcher struct {
	service string
	fn      fetchFunc
}

// regionalFetchers run once per selected region.
var regionalFetchers = []fetcher{
	{"ec2", fetchEC2},
	{"vpc", fetchVPCs},
	{"rds", fetchDatabases},
	{"dynamodb", fetchDynamoDB},
	{"elasticache", fetchElastiCache},
	{"lambda", fetchLambda},
	{"apigateway", fetchRestAPIs},
	{"apigatewayv2", fetchHTTPAPIs},
	{"elbv2", fetchLoadBalancers},
	{"sqs", fetchQueues},
	{"sns", fetchTopics},
	{"eventbridge", fetchEventBridge},
	{"states", fetchStateMachines},
	{"kinesis", fetchStreams},
	{"ecs", fetchECS},
	{"cloudformation", fetchStacks},
}

// globalFetchers run once per account: their APIs list partition-wide.
var globalFetchers = []fetcher{
	{"s3", fetchStorage},
	{"cloudfront", fetchNetworking},
	{"iam", fetchRoles},
	{"route53", fetchRoute53},
}

func partitionFor(region string) string {
	switch {
	case strings.HasPrefix(region, "cn-"):
		return "aws-cn"
	case strings.HasPrefix(region, "us-gov-"):
		return "aws-us-gov"
	default:
		return "aws"
	}
}

func callerAccountID(ctx context.Context, cfg awssdk.Config) (string, error) {
	out, err := sts.NewFromConfig(cfg).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return "", err
	}
	return awssdk.ToString(out.Account), nil
}

// fetchTags reads every tagged resource in the scope's region in a few
// paginated calls, instead of one tag call per resource per service.
func fetchTags(ctx context.Context, s scope) (map[string]map[string]string, error) {
	client := resourcegroupstaggingapi.NewFromConfig(s.cfg)
	out := map[string]map[string]string{}
	p := resourcegroupstaggingapi.NewGetResourcesPaginator(client, &resourcegroupstaggingapi.GetResourcesInput{
		ResourcesPerPage: awssdk.Int32(100),
	})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return out, err
		}
		for _, m := range page.ResourceTagMappingList {
			if len(m.Tags) == 0 {
				continue
			}
			t := make(map[string]string, len(m.Tags))
			for _, tag := range m.Tags {
				t[awssdk.ToString(tag.Key)] = awssdk.ToString(tag.Value)
			}
			out[awssdk.ToString(m.ResourceARN)] = t
		}
	}
	return out, nil
}

// errCode is the API error code of err ("AccessDeniedException"), or "".
func errCode(err error) string {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return apiErr.ErrorCode()
	}
	return ""
}

// enabledRegions returns the regions the account can use, or nil when
// that cannot be determined (no ec2:DescribeRegions permission); callers
// then scan every selected region.
func enabledRegions(ctx context.Context, cfg awssdk.Config) map[string]bool {
	out, err := ec2.NewFromConfig(cfg).DescribeRegions(ctx, &ec2.DescribeRegionsInput{AllRegions: awssdk.Bool(true)})
	if err != nil {
		return nil
	}
	enabled := map[string]bool{}
	for _, r := range out.Regions {
		if awssdk.ToString(r.OptInStatus) != "not-opted-in" {
			enabled[awssdk.ToString(r.RegionName)] = true
		}
	}
	return enabled
}

// errSummary shortens an SDK error to its API error code and message:
// the full error wraps operation and request ids that drown the cause.
func errSummary(err error) string {
	if loginExpired(err) {
		return provider.ErrLoginExpired.Error()
	}
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		msg := apiErr.ErrorMessage()
		if len(msg) > 120 {
			msg = msg[:117] + "..."
		}
		if msg == "" {
			return apiErr.ErrorCode()
		}
		return apiErr.ErrorCode() + ": " + msg
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timed out"
	}
	return err.Error()
}

// forEach runs fn on every item with at most n running at once. Fetchers
// use it for per-resource describe calls.
func forEach[T any](items []T, n int, fn func(T)) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, n)
	for _, it := range items {
		wg.Add(1)
		sem <- struct{}{}
		go func(it T) {
			defer wg.Done()
			defer func() { <-sem }()
			fn(it)
		}(it)
	}
	wg.Wait()
}

func formatTime(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.Format("2006-01-02 15:04 MST")
}

// lastSegment returns what follows the last '/' or ':' of an ARN.
func lastSegment(arn string) string {
	if i := strings.LastIndexAny(arn, "/:"); i >= 0 {
		return arn[i+1:]
	}
	return arn
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// relTo and relFrom build outgoing and incoming relations; nothing is added for an empty target.
func relTo(rs *[]model.Relation, kind model.RelationKind, target, via string) {
	if target != "" {
		*rs = append(*rs, model.Relation{Kind: kind, Target: target, Via: via})
	}
}

func relFrom(rs *[]model.Relation, kind model.RelationKind, source, via string) {
	if source != "" {
		*rs = append(*rs, model.Relation{Kind: kind, Target: source, Via: via, Incoming: true})
	}
}
