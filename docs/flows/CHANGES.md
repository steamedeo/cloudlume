# Flow changes

Newest entry on top. Behavior changes only; refactors that keep behavior identical get one line.

## 2026-12-06 · bc10593..working tree (uncommitted, follow-up)

Covers working-tree changes made after the entry below was written.

**⚠️ Risk flags**
- Scan resources: new data written to the local database. Migration 3 adds `resources.exposure`, so every saved scan now records why each resource can be reached from the internet (public IP, security group open to any address, public bucket policy, Lambda function URL with auth NONE, ...). The file is not encrypted (`internal/store/migrations.go:67#DB.migrate`, `internal/store/snapshots.go:30#SnapshotRepo.Save`).
- Scan resources: new external calls, all read-only: EC2 `DescribeRegions` once per account (`internal/provider/aws/util.go:163#enabledRegions`), S3 `GetBucketPolicyStatus` per bucket (`internal/provider/aws/storage.go:39#bucketToResource`), Lambda `ListFunctionUrlConfigs` per function (`internal/provider/aws/lambda.go:67#addFunctionURLs`).

**Scan resources**
- Added: selected opt-in regions the account has not enabled are skipped before any service is queried. They are kept as notes, not failures, and do not turn the account into a warning. If `DescribeRegions` fails, nothing is skipped.
- Added: each resource gets an `Exposure` reason (EC2, security groups, RDS, load balancers, API Gateway, Lambda function URLs, CloudFront, S3, public Route 53 records). A change in exposure is reported as a `~` change.
- Changed: account discovery keeps only `[default]` and `[profile x]` sections of `~/.aws/config`; `[sso-session x]` and `[services x]` are no longer scanned as if they were profiles (`internal/provider/aws/profiles.go:15#discoverProfiles`).

**Change scanned regions**
- Internal refactor, no flow change

**Not mapped to a flow yet**
- New in-memory views over scan results: search (`f`), changes (`c`), issues (`e`), internet entry points (`p`) and relation navigation in the detail view (`internal/tui/app.go:354#Model.handleKey`). They make no AWS or database calls. Now mapped as [Explore scan results](explore-scan-results.md).

## 2026-12-06 · bc10593..working tree (uncommitted)

**⚠️ Risk flags**
- Scan resources: invariant "resource data stays in memory" replaced. Every scan is now written to SQLite tables `scans`, `resources`, `edges` (`internal/store/snapshots.go:30#SnapshotRepo.Save`). The file is not encrypted and holds metadata from every account: IPs, endpoints, tags, IAM trust principals, HTTP subscription URLs and CloudFormation stack outputs.
- Scan resources: new external calls, all read-only: STS `GetCallerIdentity`, the Resource Groups Tagging API, and API Gateway v1/v2, ELBv2, SQS, SNS, EventBridge, Step Functions, Kinesis, ECS, ElastiCache, CloudFormation, IAM, Route 53, plus S3 notification config, Lambda event source mappings, and EC2 VPC/subnet/security group listings (`internal/provider/aws/aws.go:110#Provider.FetchResources`).
- Scan resources: startup now shows the last saved scan before any live call, so the dashboard can show stale data labeled "cached" (`internal/tui/index.go:11#Model.applyCached`).

**Scan resources**
- Added: snapshot load at startup; the loading screen is skipped when every account has a saved scan.
- Added: STS identity check per account; a profile with broken credentials now fails fast with "resolve identity".
- Added: 16 regional and 4 global services, all queried concurrently (max 12 at once), with tags merged from the tagging API.
- Added: each resource carries ARN, aliases and relations (invokes, routes-to, triggers, publishes-to, notifies, targets, dead-letters-to, uses-role, in-network, secured-by, allows-from, ...), resolved into a two-way graph after each scan.
- Added: each scan is saved, diffed against the previous scan of the same regions, and pruned to 20 per account; new and changed resources are marked `+` / `~` and counted in the header.
- Changed: a failing service no longer disappears silently. It is reported as a partial failure, the account shows a warning, and `e` lists the failures. Only a total failure (or broken credentials) marks the account down.
- Changed: per-account timeout raised from 45 seconds to 2 minutes.
- Changed: S3 notification config is read from each bucket's own region.

**Change scanned regions**
- Changed: the first rescan after a region change starts a new diff baseline, so it shows no changes and clears the previous `+` / `~` marks for that account.

