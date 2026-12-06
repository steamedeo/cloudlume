// Package aws implements the cloudlume provider.Provider interface for
// Amazon Web Services, using local credentials only (profiles in
// ~/.aws/config and ~/.aws/credentials, env vars, SSO) — cloudlume never
// accepts or stores AWS secrets itself.
package aws

import (
	"context"
	"fmt"
	"sync"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"

	"github.com/steamedeo/cloudlume/internal/config"
	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/settings"
)

// Provider is the AWS backend. Its only state is which regions to scan:
// the user's selection from the settings page, which can change while the
// app is running. Everything else is fetched fresh.
type Provider struct {
	cfg config.Config

	mu              sync.RWMutex
	selectedRegions []string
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

// loadConfig builds an aws.Config for one profile+region, using the
// standard local credential chain (shared config/credentials, env vars,
// SSO, instance/container roles) — never explicit keys passed in by
// cloudlume.
func loadConfig(ctx context.Context, profile, region string) (awssdk.Config, error) {
	return awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithSharedConfigProfile(profile),
		awsconfig.WithRegion(region),
	)
}

// FetchResources queries every supported resource category, across every
// configured region, for one account, and merges the results. Per-region
// failures (e.g. a service not available, or a permissions gap) are
// attached to the account status rather than aborting the whole fetch.
func (p *Provider) FetchResources(ctx context.Context, account model.Account) ([]model.Resource, error) {
	regions := p.regionsFor(account.Name)

	var (
		mu        sync.Mutex
		resources []model.Resource
		firstErr  error
	)

	var wg sync.WaitGroup
	for _, region := range regions {
		wg.Add(1)
		go func(region string) {
			defer wg.Done()

			cfg, err := loadConfig(ctx, account.Name, region)
			if err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = fmt.Errorf("%s/%s: %w", account.Name, region, err)
				}
				mu.Unlock()
				return
			}

			var regionResources []model.Resource
			regionResources = append(regionResources, fetchEC2(ctx, cfg, account, region)...)
			regionResources = append(regionResources, fetchDatabases(ctx, cfg, account, region)...)
			regionResources = append(regionResources, fetchDynamoDB(ctx, cfg, account, region)...)
			regionResources = append(regionResources, fetchLambda(ctx, cfg, account, region)...)

			mu.Lock()
			resources = append(resources, regionResources...)
			mu.Unlock()
		}(region)
	}

	// S3 and CloudFront are global(-ish) listing APIs, not per-region —
	// fetch them once using the first region's credentials/config.
	wg.Add(1)
	go func() {
		defer wg.Done()
		cfg, err := loadConfig(ctx, account.Name, regions[0])
		if err != nil {
			return
		}
		var globalResources []model.Resource
		globalResources = append(globalResources, fetchStorage(ctx, cfg, account)...)
		globalResources = append(globalResources, fetchNetworking(ctx, cfg, account)...)

		mu.Lock()
		resources = append(resources, globalResources...)
		mu.Unlock()
	}()

	wg.Wait()

	if len(resources) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return resources, nil
}
