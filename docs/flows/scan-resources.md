# Scan resources

> At startup cloudlume shows the last saved scan of every local AWS profile right away, then scans each account live (again whenever the user presses `r`): every supported service in the selected regions, plus tags and the links between resources. Each scan is saved locally and compared with the previous one.

- **Status:** active
- **Trigger:** CLI launch (`cloudlume`), which runs one automatic scan; then the `r` key for each manual rescan
- **Entry points:** `cmd/cloudlume/main.go:26#run`, `internal/tui/app.go:168#Model.Init`, `internal/tui/app.go:354#Model.handleKey`
- **Last updated:** 2026-12-06 (bc10593 + working tree, follow-up)

## Path

```text
run() -> store.Open -> SnapshotRepo.Latest -> ApplyRegions(regions) -> Provider.Accounts -> Model.applyCached(snapshots) -> Model.startFetchAll -> fetchAccountCmd(account) -> Provider.FetchResources(account, 🔒 credentials) -> EXT:AWS {STS, DescribeRegions, 20 services, Tagging} -> applyTags -> SnapshotRepo.Save(snapshot) -> DB:scans + DB:resources + DB:edges -> Model.Update(resourcesMsg) -> TUI table
  ├─ run() -> config.Load -> FILE:cloudlume.yaml {regions, exclude}
  ├─ store.Open -> SettingsRepo.Load -> DB:settings {scan.regions}
  ├─ Provider.Accounts -> discoverProfiles -> FILE:~/.aws/config + FILE:~/.aws/credentials (profile names only)
  ├─ Model.handleKey(r) -> Model.startFetchAll (rescan)
  ├─ if region not opted in: Provider.FetchResources -> skipped -> Model.notes
  ├─ if a service fails: Provider.FetchResources -> PartialError -> Model.issues
  ├─ if STS or every job fails: Model.Update -> health down, previous data kept
  └─ if save fails: SnapshotRepo.Save -> Model.issues ("snapshot not saved")
```

## Diagram

```mermaid
sequenceDiagram
    actor User
    participant CLI as CLI main
    participant Files as Local files (yaml, ~/.aws)
    participant DB as Local SQLite
    participant TUI
    participant Prov as AWS provider
    participant AWS as AWS APIs
    User->>CLI: cloudlume
    CLI->>Files: read cloudlume.yaml (region overrides, exclude)
    CLI->>DB: open, migrate, SELECT settings, load latest scan per account
    CLI->>Prov: SetRegions(saved regions)
    CLI->>TUI: start program with cached snapshots
    TUI->>Prov: Accounts()
    Prov->>Files: read profile names from ~/.aws/config + credentials
    Prov-->>TUI: accounts (minus excluded)
    TUI-->>User: cached resources (if every account has a saved scan)
    loop every account, in parallel (also on r key)
        TUI->>Prov: FetchResources(account), 2 min timeout
        Prov->>AWS: STS GetCallerIdentity
        Prov->>AWS: EC2 DescribeRegions (drop opt-in regions not enabled)
        Prov->>AWS: 16 regional services per region, 4 global services, tagging API (concurrent, max 12)
        Prov-->>TUI: resources, or resources + failed/skipped parts, or error
        TUI->>DB: INSERT scan, resources, edges; diff vs previous scan; prune to 20
    end
    TUI-->>User: table with +/~ marks, relations, warnings, Δ count
```

## Steps

1. **Load cloudlume.yaml** `internal/config/config.go:34#Load`
   - Data: `regions` (profile name to region list, `*` for all) and `exclude` (profile names), read from `./cloudlume.yaml|yml` or `~/.cloudlume.yaml|yml`.
   - Notes: missing file means empty config. A parse error aborts startup (`cmd/cloudlume/main.go:26#run`).
2. **Open local database and migrate** `internal/store/store.go:41#Open`
   - Data: creates `<UserConfigDir>/cloudlume/cloudlume.db` (dir mode 0700), runs pending migrations (`internal/store/migrations.go:67#DB.migrate`). Migration 2 adds the `scans`, `resources` and `edges` tables; migration 3 adds the `resources.exposure` column.
   - Notes: refuses to start if the DB schema is newer than this build.
3. **Load saved settings and the last scans** `internal/store/snapshots.go:104#SnapshotRepo.Latest`
   - Data: settings via `internal/store/settings.go:25#SettingsRepo.Load` (falls back to `us-east-1`). Then, for every account, its newest row in `scans` with its `resources` and `edges`, rebuilt into `model.Snapshot` values (`internal/store/snapshots.go:163#SnapshotRepo.loadResources`).
   - Notes: a failure loading snapshots only prints a warning and starts without cache (`cmd/cloudlume/main.go:26#run`).
4. **Register provider and apply saved regions** `internal/provider/provider.go:102#ApplyRegions`
   - Data: region codes pushed into the AWS provider via `internal/provider/aws/regions.go:54#Provider.SetRegions`. The TUI starts with the snapshot store and cached snapshots (`cmd/cloudlume/main.go:26#run`).
5. **Discover accounts, then show cached data** `internal/tui/index.go:11#Model.applyCached`
   - Data: accounts come from `internal/tui/app.go:184#discoverAccountsCmd` → `internal/provider/aws/aws.go:47#Provider.Accounts` → `internal/provider/aws/profiles.go:15#discoverProfiles` (every section of `~/.aws/credentials`; in `~/.aws/config` only `[default]` and `[profile x]`, so `[sso-session x]` and `[services x]` are not treated as profiles). Cached snapshots of discovered accounts fill `byAccount`; the account status gets the snapshot's count and time. Snapshots of accounts no longer discovered are dropped.
   - Notes: when every account has a snapshot, the loading screen is skipped and the header says "cached <time>" until the live scan lands. Profiles in `exclude` are dropped.
6. **Start a fetch per account** `internal/tui/refresh.go:43#Model.startFetchAll`
   - Data: marks each account in `inFlight` with the current `scanGen`; starts the spinner.
   - Notes: runs once on `accountsMsg` (`internal/tui/app.go:238#Model.Update`) and on each `r` press. An account already fetching under the same generation is skipped.
7. **Fetch one account and save the scan** `internal/tui/app.go:203#fetchAccountCmd`
   - Data: account in; `resourcesMsg` out (resources, error, fetch time, generation, diff, save error).
   - Notes: 2 minute timeout for the whole account (was 45 seconds). On success or partial success the scan is saved (step 12) inside the same command, off the UI thread.
8. **Resolve regions and identity** `internal/provider/aws/aws.go:125#Provider.FetchResources`
   - Data: regions from `internal/provider/aws/aws.go:70#Provider.regionsFor` (cloudlume.yaml override wins, else Settings). 🔒 Credentials come from the SDK default chain via `internal/provider/aws/aws.go:100#loadConfig`. The account id comes from STS `GetCallerIdentity` (`internal/provider/aws/util.go:116#callerAccountID`).
   - Data: then EC2 `DescribeRegions` (`internal/provider/aws/util.go:163#enabledRegions`) lists which opt-in regions the account has enabled; selected regions that are not enabled are dropped from the scan and recorded as "region not enabled for this account".
   - Notes: if credentials or STS fail, the whole account fails ("resolve identity: ..."). If `DescribeRegions` fails, no region is dropped.
9. **Query every service concurrently** `internal/provider/aws/aws.go:125#Provider.FetchResources`
   - Data: one job per (region, regional fetcher) and one per global fetcher, listed in `internal/provider/aws/util.go:77#regionalFetchers`; at most 12 run at once. Each builds `model.Resource` values with ARN, tags (where the listing returns them), aliases (DNS names, IPs, URLs), `Relations`, and an `Exposure` reason when the resource can be reached from the internet (EC2 public IP, security group open to any address, publicly accessible RDS, internet-facing load balancer, public API Gateway, Lambda function URL with its auth type, CloudFront distribution, public S3 bucket policy, record in a public Route 53 zone):
     - EC2 instances, VPCs, subnets, security groups (`internal/provider/aws/ec2.go:15#fetchEC2`, `internal/provider/aws/ec2.go:96#fetchVPCs`)
     - RDS, ElastiCache, DynamoDB (`internal/provider/aws/database.go:16#fetchDatabases`, `internal/provider/aws/database.go:91#fetchElastiCache`, `internal/provider/aws/dynamodb.go:14#fetchDynamoDB`)
     - Lambda with event source mappings and function URLs (`internal/provider/aws/lambda.go:16#fetchLambda`, `internal/provider/aws/lambda.go:67#addFunctionURLs`)
     - API Gateway REST and HTTP/WebSocket with integrations (`internal/provider/aws/apigateway.go:20#fetchRestAPIs`, `internal/provider/aws/apigateway.go:107#fetchHTTPAPIs`)
     - Load balancers, target groups and target health (`internal/provider/aws/elb.go:17#fetchLoadBalancers`)
     - SQS, SNS with subscriptions, EventBridge buses/rules/targets, Step Functions definitions, Kinesis (`internal/provider/aws/messaging.go:26#fetchQueues`, `internal/provider/aws/messaging.go:121#fetchTopics`, `internal/provider/aws/messaging.go:176#fetchEventBridge`, `internal/provider/aws/messaging.go:271#fetchStateMachines`, `internal/provider/aws/messaging.go:359#fetchStreams`)
     - ECS clusters, services and task definitions (`internal/provider/aws/ecs.go:19#fetchECS`)
     - CloudFormation stacks with outputs (`internal/provider/aws/cloudformation.go:18#fetchStacks`)
     - Global, once per account: S3 with notifications and bucket policy status, both read from the bucket's own region (`internal/provider/aws/storage.go:16#fetchStorage`, `internal/provider/aws/storage.go:39#bucketToResource`), CloudFront (`internal/provider/aws/networking.go:16#fetchNetworking`), IAM roles with trust principals and instance profiles (`internal/provider/aws/iam.go:21#fetchRoles`), Route 53 zones and A/AAAA/CNAME records (`internal/provider/aws/route53.go:18#fetchRoute53`)
   - Notes: all calls are read-only (List/Describe/Get). Lambda environment variables are counted, their values are not kept. SNS email/SMS subscribers are counted but their addresses are not kept. A fetcher error keeps what it read so far and is recorded as a failure.
10. **Merge tags** `internal/provider/aws/aws.go:319#applyTags`
    - Data: tags from the Resource Groups Tagging API, per scanned region plus `us-east-1` for global services (`internal/provider/aws/util.go:126#fetchTags`), matched by ARN. Tags from the service's own listing win. A `Name` tag replaces an id-only display name.
11. **Report failed services and skipped regions** `internal/provider/aws/aws.go:125#Provider.FetchResources`
    - Data: each failure as "service (region): ErrorCode: message" (`internal/provider/aws/util.go:179#errSummary`); each skipped region from step 8 as a separate `Skipped` entry.
    - Notes: failures or skips return the resources plus a `model.PartialError` (`internal/model/snapshot.go:198#IsPartial`). Skipped regions alone do not make the account a warning; they are kept as notes. If every job failed, the account fails with the first failure.
12. **Save the scan and diff it** `internal/store/snapshots.go:30#SnapshotRepo.Save`
    - Data: finds the account's newest scan with the same scope (sorted region list, `internal/provider/aws/aws.go:87#Provider.Scope`), diffs it against the new resources (`internal/model/snapshot.go:51#DiffResources`), then in one transaction inserts a `scans` row, one `resources` row per resource (ids, ARN, name, status, health, details, tags, aliases as JSON, exposure) and one `edges` row per relation, and deletes all but the newest 20 scans of the account (cascades to `resources` and `edges`).
    - Notes: no diff for the first scan or after the region selection changed. A change in `Exposure` counts as a change (`internal/model/snapshot.go:87#changedFields`). Traffic counters (labels containing count, size, messages, running, pending, targets) are not counted as changes. A save error is reported as an account issue but does not drop the fetched resources.
13. **Store results in memory and render** `internal/tui/app.go:238#Model.Update`
    - Data: on `resourcesMsg`, clears `inFlight` (`internal/tui/refresh.go:60#Model.finishFetch`). Full failure: health down, error kept in `issues`, previous (possibly cached) resources stay. Success or partial: replaces `byAccount[account]`, health ok or warn, failures in `issues`, skipped regions in `notes`, diff in `diffs`, clears the cached flag, and rebuilds the flat resource list, relation graph (`internal/model/graph.go:32#BuildGraph`) and `+`/`~` marks (`internal/tui/index.go:37#Model.rebuildIndex`).
    - Notes: a result from an older scan generation is dropped. The main panel shows "N services could not be read, press e"; the header shows a Δ count of changes.

## Data touched

| Store / system | Read | Write | Fields |
|---|---|---|---|
| `cloudlume.yaml` / `~/.cloudlume.yaml` | ✅ | ❌ | `regions`, `exclude` |
| `~/.aws/config`, `~/.aws/credentials` (via ini) | ✅ | ❌ | profile section names only |
| AWS SDK credential chain | ✅ | ❌ | 🔒 access keys / session tokens / SSO tokens (SDK internal) |
| SQLite `cloudlume.db`: `schema_version` | ✅ | ✅ | `version` (only when migrating) |
| SQLite `cloudlume.db`: `settings` | ✅ | ❌ | `scan.regions` |
| SQLite `cloudlume.db`: `scans` | ✅ | ✅ | provider, account, scope, scanned_at, resource count; pruned to 20 per account |
| SQLite `cloudlume.db`: `resources` | ✅ | ✅ | account id, region, type, id, ARN, name, status, health, details (IPs, endpoints, stack outputs, images, trust principals), tags, aliases, exposure (why it is reachable from the internet) |
| SQLite `cloudlume.db`: `edges` | ✅ | ✅ | holder, kind, target (ARN, URL, DNS name, IP), via |
| AWS STS | ✅ | ❌ | caller account id |
| AWS EC2 `DescribeRegions` | ✅ | ❌ | region names and opt-in status |
| AWS Resource Groups Tagging API | ✅ | ❌ | tags by ARN |
| AWS EC2, RDS, ElastiCache, DynamoDB, Lambda, API Gateway v1/v2, ELBv2, SQS, SNS, EventBridge, Step Functions, Kinesis, ECS, CloudFormation (per region) | ✅ | ❌ | resource metadata, relations, health; Step Functions definitions are parsed in memory only for ARNs |
| AWS S3, CloudFront, IAM, Route 53 (global) | ✅ | ❌ | buckets, notifications and policy status (public or not), distributions and origins, roles and trust policies, zones and records |
| TUI memory (`statuses`, `byAccount`, `issues`, `notes`, `diffs`, `marks`, `all`, `graph`, `cached`) | ✅ | ✅ | per-account health, issues, skipped regions, resources, changes, relation graph |

## Invariants

- cloudlume never reads, asks for or stores AWS secrets itself; credentials come only from the SDK default chain in `loadConfig`.
- Every AWS call is read-only (List / Describe / Get).
- Profiles listed in `exclude` are never scanned, and their saved snapshots are not shown.
- Saved regions are applied to the provider before the first scan starts.
- A per-profile region override in cloudlume.yaml always takes precedence over the Settings regions.
- At most one fetch per account is in flight for a given scan generation.
- A result from an older scan generation never overwrites state from a newer one.
- Lambda environment variable values and SNS email/SMS addresses are never stored or shown.
- A scan is only diffed against an earlier scan of the same scope.
- At most 20 scans per account are kept on disk.
- A service that fails does not hide the resources of the services that worked.
- Only `[default]` and `[profile x]` sections of `~/.aws/config` become accounts.
- A selected region that the account has not opted into is skipped, never reported as a failure.

## Open questions

- If a service fails briefly, its resources show as "removed" in that scan's diff and "added" in the next one.
- The snapshot database is not encrypted. It holds resource metadata from every scanned account, including CloudFormation outputs, tags, IPs, HTTP subscription URLs and trust policies. Outputs in particular can hold values teams consider sensitive. Since migration 3 it also stores, per resource, why it is reachable from the internet, which amounts to a list of each account's public attack surface.
- When a live fetch fails completely, the account keeps showing its previous (possibly cached) data next to a "down" marker, and the header keeps saying "cached".
- S3 bucket policy status is read with errors ignored: a bucket the caller may not inspect is shown as not public, which can under-report exposure.
- `model.Account.Region` is set at discovery but nothing in the fetch path reads it.
- Per-resource calls (S3 location and notifications, DynamoDB DescribeTable, SQS attributes, target health, EventBridge targets, Step Functions definitions, API Gateway resources) run with small worker pools. Very large accounts may still hit the 2 minute timeout; the services cut off are then reported as "timed out" failures and the rest is kept.
