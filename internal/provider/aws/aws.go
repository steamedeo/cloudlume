// Package aws implements the cloudlume provider.Provider interface for
// Amazon Web Services, using local credentials only (profiles in
// ~/.aws/config and ~/.aws/credentials, env vars, SSO) — cloudlume never
// accepts or stores AWS secrets itself.
package aws

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/smithy-go/middleware"

	"github.com/steamedeo/cloudlume/internal/config"
	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/provider"
	"github.com/steamedeo/cloudlume/internal/settings"
)

// Provider is the AWS backend. Its only state is which regions to scan:
// the user's selection from the settings page, which can change while the
// app is running. Everything else is fetched fresh.
type Provider struct {
	cfg config.Config

	mu              sync.RWMutex
	selectedRegions []string
	recorder        provider.CallRecorder // may be nil
}

// New constructs an AWS provider using the given cloudlume settings for
// per-profile region overrides and profile exclusions. It scans
// settings.DefaultRegion until SetRegions is called.
func New(cfg config.Config) *Provider {
	return &Provider{
		cfg:             cfg,
		selectedRegions: []string{settings.DefaultRegion},
	}
}

func (p *Provider) Name() string { return "aws" }

// Accounts discovers every local AWS profile not excluded in cloudlume's
// own config. Which regions each one is scanned in is resolved per fetch
// (see regionsFor), so a settings change applies without rediscovery.
func (p *Provider) Accounts(ctx context.Context) ([]model.Account, error) {
	names := discoverProfiles()
	if len(names) == 0 {
		names = []string{"default"}
	}

	accounts := make([]model.Account, 0, len(names))
	for _, name := range names {
		if p.cfg.IsExcluded(name) {
			continue
		}
		accounts = append(accounts, model.Account{
			Provider: p.Name(),
			Name:     name,
			Region:   p.regionsFor(name)[0],
		})
	}
	return accounts, nil
}

// regionsFor resolves the regions to scan for one profile: an explicit
// per-profile override from cloudlume.yaml wins, otherwise the regions
// selected on the settings page. It never returns an empty list.
func (p *Provider) regionsFor(profile string) []string {
	if override, ok := p.cfg.RegionsFor(profile); ok {
		return override
	}

	p.mu.RLock()
	defer p.mu.RUnlock()
	if len(p.selectedRegions) > 0 {
		out := make([]string, len(p.selectedRegions))
		copy(out, p.selectedRegions)
		return out
	}
	return []string{settings.DefaultRegion}
}

// Scope describes what a fetch for account covers: its regions, sorted.
// Snapshots are only diffed against earlier ones with the same scope.
func (p *Provider) Scope(account model.Account) string {
	regions := p.regionsFor(account.Name)
	sort.Strings(regions)
	return strings.Join(regions, ",")
}

// loadConfig builds an aws.Config for one profile+region, using the
// standard local credential chain (shared config/credentials, env vars,
// SSO, instance/container roles) — never explicit keys passed in by
// cloudlume.
//
// Retries are adaptive: on throttling the client slows itself down and
// retries, instead of failing the service after three quick attempts.
func (p *Provider) loadConfig(ctx context.Context, profile, region string) (awssdk.Config, error) {
	opts := []func(*awsconfig.LoadOptions) error{
		awsconfig.WithSharedConfigProfile(profile),
		awsconfig.WithRegion(region),
		awsconfig.WithRetryMode(awssdk.RetryModeAdaptive),
		awsconfig.WithRetryMaxAttempts(8),
	}
	if signsInWithSSO(profile) {
		// The SDK prefers a static key of the same name in the credentials
		// file, often a leftover; the AWS CLI prefers the SSO login. Do as
		// the CLI does: an empty list means no credentials file at all.
		opts = append(opts, awsconfig.WithSharedCredentialsFiles([]string{}))
	}
	p.mu.RLock()
	rec := p.recorder
	p.mu.RUnlock()
	if rec != nil {
		opts = append(opts, awsconfig.WithAPIOptions([]func(*middleware.Stack) error{countCalls(rec, profile)}))
	}
	return awsconfig.LoadDefaultConfig(ctx, opts...)
}

// homeRegion is where identity, region and global-service calls go: a
// region every account has enabled. In other partitions it is the first
// selected region.
func homeRegion(regions []string) string {
	if partitionFor(regions[0]) == "aws" {
		return "us-east-1"
	}
	return regions[0]
}

// FetchResources resolves the account id, then runs every regional
// fetcher in every selected region and every global fetcher once, all
// concurrently, and finally merges in tags from the Resource Groups
// Tagging API. A service that cannot be read (permissions, availability)
// does not fail the account: the rest is returned with a
// *model.PartialError listing what was skipped.
func (p *Provider) FetchResources(ctx context.Context, account model.Account) ([]model.Resource, error) {
	regions := p.regionsFor(account.Name)

	baseCfg, err := p.loadConfig(ctx, account.Name, homeRegion(regions))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", account.Name, err)
	}
	accountID, err := callerAccountID(ctx, baseCfg)
	if loginExpired(err) {
		return nil, fmt.Errorf("%s: %w", account.Name, provider.ErrLoginExpired)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: resolve identity: %s", account.Name, errSummary(err))
	}

	// Opt-in regions (eu-south-1, ap-east-1, ...) reject every call until
	// the account enables them: skip those instead of failing each service.
	var skipped []string
	if enabled := enabledRegions(ctx, baseCfg); enabled != nil {
		var keep []string
		for _, r := range regions {
			if enabled[r] {
				keep = append(keep, r)
			} else {
				skipped = append(skipped, r+": region not enabled for this account")
			}
		}
		regions = keep
	}

	type job struct {
		service string
		fn      fetchFunc
		scope   scope
	}
	var jobs []job
	var tagScopes []scope
	tagRegions := map[string]bool{}
	for _, region := range regions {
		cfg, err := p.loadConfig(ctx, account.Name, region)
		if err != nil {
			return nil, fmt.Errorf("%s/%s: %w", account.Name, region, err)
		}
		sc := newScope(cfg, account, accountID, region)
		for _, f := range regionalFetchers {
			jobs = append(jobs, job{f.service, f.fn, sc})
		}
		tagScopes = append(tagScopes, sc)
		tagRegions[region] = true
	}
	// Global services list from one endpoint; they report region "global".
	global := newScope(baseCfg, account, accountID, "global")
	for _, f := range globalFetchers {
		jobs = append(jobs, job{f.service, f.fn, global})
	}
	// CloudFront and Route 53 tags live in us-east-1's tagging endpoint.
	if !tagRegions["us-east-1"] && partitionFor(baseCfg.Region) == "aws" {
		cfg := baseCfg.Copy()
		cfg.Region = "us-east-1"
		tagScopes = append(tagScopes, newScope(cfg, account, accountID, "us-east-1"))
	}

	var (
		mu        sync.Mutex
		resources []model.Resource
		failures  []failure
		tags      = map[string]map[string]string{}
		wg        sync.WaitGroup
		sem       = make(chan struct{}, maxConcurrentCalls)
	)
	fail := func(service, region string, err error) {
		mu.Lock()
		failures = append(failures, failure{service: service, region: region, code: errCode(err), summary: errSummary(err)})
		mu.Unlock()
	}

	for _, j := range jobs {
		wg.Add(1)
		go func(j job) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			rs, err := j.fn(ctx, j.scope)
			if err != nil {
				fail(j.service, j.scope.region, err)
			}
			mu.Lock()
			resources = append(resources, rs...)
			mu.Unlock()
		}(j)
	}
	for _, sc := range tagScopes {
		wg.Add(1)
		go func(sc scope) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			found, err := fetchTags(ctx, sc)
			if err != nil {
				fail("tagging", sc.region, err)
			}
			mu.Lock()
			for arn, t := range found {
				tags[arn] = t
			}
			mu.Unlock()
		}(sc)
	}
	wg.Wait()

	applyTags(resources, tags)

	lines := summarizeFailures(failures)
	if len(resources) == 0 && len(failures) > 0 && len(failures) == len(jobs)+len(tagScopes) {
		return nil, fmt.Errorf("%s: %s", account.Name, strings.Join(lines, "; "))
	}
	if len(lines) > 0 || len(skipped) > 0 {
		return resources, &model.PartialError{Failures: lines, Skipped: skipped}
	}
	return resources, nil
}

// failure is one fetcher or tagging call that returned an error.
type failure struct {
	service, region, code, summary string
}

// credentialRejected are the codes AWS returns in a region where the
// credentials are not valid, typically an opt-in region the account has
// not enabled.
var credentialRejected = map[string]bool{
	"InvalidClientTokenId":        true,
	"UnrecognizedClientException": true,
	"AuthFailure":                 true,
}

// summarizeFailures turns per-service failures into a few readable
// lines: a region where every call rejected the credentials becomes one
// line, and so does an error code shared by several services (typically
// AccessDenied across the board). The rest stay one line per service.
func summarizeFailures(fs []failure) []string {
	var lines []string

	byRegion := map[string][]failure{}
	for _, f := range fs {
		byRegion[f.region] = append(byRegion[f.region], f)
	}
	var rest []failure
	for region, rfs := range byRegion {
		allRejected := len(rfs) >= 3
		for _, f := range rfs {
			if !credentialRejected[f.code] {
				allRejected = false
			}
		}
		if allRejected {
			lines = append(lines, fmt.Sprintf("%s: every call rejected the credentials (%s); the region is probably not enabled for this account",
				region, rfs[0].code))
			continue
		}
		rest = append(rest, rfs...)
	}

	byCode := map[string][]failure{}
	for _, f := range rest {
		byCode[f.code] = append(byCode[f.code], f)
	}
	for code, cfs := range byCode {
		if len(cfs) < 3 || code == "" {
			for _, f := range cfs {
				lines = append(lines, fmt.Sprintf("%s (%s): %s", f.service, f.region, f.summary))
			}
			continue
		}
		var where []string
		for _, f := range cfs {
			where = append(where, f.service+" ("+f.region+")")
		}
		sort.Strings(where)
		line := fmt.Sprintf("%s on %d services: %s", code, len(cfs), strings.Join(where, ", "))
		if strings.Contains(code, "AccessDenied") || code == "UnauthorizedOperation" {
			line = fmt.Sprintf("%s on %d services: the profile needs read-only permissions (for example the ReadOnlyAccess managed policy): %s",
				code, len(cfs), strings.Join(where, ", "))
		}
		lines = append(lines, line)
	}
	sort.Strings(lines)
	return lines
}

// maxConcurrentCalls bounds how many fetchers run at once per account, so
// many regions × many services do not trip API rate limits.
const maxConcurrentCalls = 12

// applyTags merges tags found by the tagging API into resources whose own
// listing call did not return them, and promotes a Name tag to the
// display name when the resource has no better one than its id.
func applyTags(resources []model.Resource, tags map[string]map[string]string) {
	for i := range resources {
		r := &resources[i]
		if t, ok := tags[r.ARN]; ok {
			if r.Tags == nil {
				r.Tags = map[string]string{}
			}
			for k, v := range t {
				if _, set := r.Tags[k]; !set {
					r.Tags[k] = v
				}
			}
		}
		if n := r.Tags["Name"]; n != "" && (r.Name == "" || r.Name == r.ID) {
			r.Name = n
		}
	}
}
