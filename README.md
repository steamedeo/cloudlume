# cloudlume

A k9s-style terminal dashboard for cloud resources. Uses your local AWS
credentials to map resources across accounts into one organized view.
No agents, no server-side component, no credentials of its own.

## What it does

- Auto-discovers every local AWS profile (`~/.aws/config`,
  `~/.aws/credentials`, SSO, env vars) and scans each one concurrently.
- Scans only the regions you pick on the in-app Settings page
  (`us-east-1` by default), saved in a local SQLite database.
- Aggregates resources from all accounts together in one view.
- Groups resources by category in a table with a detail
  view per resource: ARN, tags, and its relations to other resources.
- Maps how resources connect (API → Lambda, queue → Lambda, DNS → load
  balancer → target group → instance, rule → target, ...) and lets you
  follow those links from resource to resource. Links that configuration
  does not show can be added by hand.
- Lists what is reachable from the internet (public DNS names, CDNs,
  APIs, internet-facing load balancers, Lambda function URLs, public IPs,
  publicly accessible databases, public buckets, security groups open to
  any address), with the DNS names that lead to each and what is behind it.
- Global search across every account by name, id, ARN, URL, DNS name, IP,
  tag or detail value: paste an identifier from a log line and jump to it.
- Saves every scan locally: startup shows the last known state instantly,
  and each scan is compared with the previous one to show what changed.
- Read-only: it only ever calls List/Describe/Get APIs.

## Resources covered

| Category | Resources |
| --- | --- |
| Networking | CloudFront distributions, API Gateway (REST, HTTP, WebSocket), load balancers and target groups, Route 53 zones and records, VPCs, subnets, security groups |
| EC2 | Instances |
| Lambda | Functions (with event source mappings) |
| Containers | ECS clusters and services |
| Databases | RDS instances, DynamoDB tables, ElastiCache clusters |
| Storage | S3 buckets (with event notifications) |
| Integration | SQS queues, SNS topics, EventBridge buses and rules, Step Functions state machines, Kinesis streams |
| IAM | Roles (with who may assume them) |
| Stacks | CloudFormation stacks (CDK and SAM included) |

Tags come from the Resource Groups Tagging API, a few calls per region.
If some services cannot be read (missing permissions, for example), the
rest still load and the account shows a warning; press `e` to see which
services failed.

### Relations

Each resource's detail view lists what it depends on and what uses it.
Links come from the resources' own configuration:

| From | Relation | To |
| --- | --- | --- |
| API Gateway route | invokes / routes-to | Lambda, SQS, load balancer, HTTP backend |
| CloudFront distribution | routes-to | origin (S3 bucket, load balancer, API, ...) |
| Route 53 record | routes-to | alias target, CNAME or IP |
| Load balancer → target group | routes-to | instance, IP, Lambda, ECS service |
| SQS queue, Kinesis stream, DynamoDB stream | triggers | Lambda (event source mapping) |
| SNS topic | publishes-to | subscriber |
| S3 bucket | notifies | Lambda, SQS, SNS, EventBridge |
| EventBridge rule | listens-on, targets | bus, target |
| Step Functions state machine | invokes | resources named in its definition |
| SQS queue, Lambda, rule target | dead-letters-to | DLQ |
| Lambda, ECS service, instance, state machine | uses-role | IAM role |
| Most compute and data | in-network, secured-by | VPC/subnet, security group |
| Security group | allows-from | security group |

#### Manual relations

Some links are not in any configuration cloudlume reads, such as a function
reading a table. Add them from a resource's detail view:

1. Press `a` and type to find the other resource. `Space` marks several.
2. Press `Enter`, pick the relation (reads/writes, reads, writes, invokes,
   related-to) and press `Enter` again.

`Tab` flips the direction, to add what uses the resource instead. Manual
relations show on both resources, marked "manual"; `d` removes the selected
one. They are saved in the local database, never in AWS, and rescans keep
them. If a scan later finds the same relation, it is shown once, as detected.

The **Manual** tab (`0`) lists every manual relation of the selected account.

### Problems

Press `w` to see what is wrong in the selected account (or all accounts),
worst first. `Enter` opens the resource. A badge in the header shows how many
are already known.

| Checked | Reported |
| --- | --- |
| Last scan (no extra calls) | Messages in dead-letter queues, failing or disabled Lambda triggers, failed or rolled back stacks, disabled rules or rules with no targets, unconfirmed SNS subscriptions, missing ECS tasks, unhealthy targets, failed load balancers and databases, links to a function or topic that does not exist |
| CloudWatch alarms | Alarms that are firing, except those target tracking uses for scaling |
| CloudWatch metrics | Lambda errors and throttles |

Alarms and metrics cover the last hour, or the time span chosen in Settings
(up to 7 days). `t` switches it for as long as cloudlume runs.

AWS counts a run as successful when the code catches an error and only logs
it. To find those, press `o` in this view: it searches the logs of every
Lambda function in the selected account (or all accounts) and lists the ones
that logged errors. `Enter` shows a function's errors, and `Enter` again
opens its page. It makes one or more calls per function, at most 500
functions at a time, and stops when you close it or reach the daily limit.

CloudWatch is only asked when you open this view. Results are reused for 10
minutes; `r` checks again. AWS bills metrics at about $0.01 per 1,000, so
only functions that ran recently are read, at most 5,000 metrics per check,
and the view shows how many were read. Anything that could not be checked is
listed under "Not checked".

The profile needs `cloudwatch:DescribeAlarms`, `cloudwatch:ListMetrics` and
`cloudwatch:GetMetricData` (all in `ReadOnlyAccess`).

### API usage

The footer counts the API calls cloudlume made today, retries included, over
every account and every restart. It turns amber at 80% of the daily limit.
Once the limit is reached, scans, problem checks and log searches ask before
they start. A scan already running always finishes, so it can end slightly
over.

Settings has a limit for calls (20,000) and one for paid CloudWatch metrics
(5,000, about $0.05), and shows which accounts and services make the most
calls. `Tab` in Settings opens the **API usage** tab: calls, paid metrics and
estimated cost for each of the last 90 days, and which accounts and services
made the selected day's calls. Set a limit to 0 to remove it. Calls other tools make are not counted,
and the cost is an estimate, not your bill.

### Error logs

Press `o` on a Lambda function's page to read the errors it logged, over the
same time span as the problems view; `t` switches it. Messages that only differ in ids and numbers are
grouped with a count, and the latest one is shown in full.

Logs are read only when you ask, newest first, up to a limit; the title then
says how far back it got. They can hold sensitive data, so they are
never saved. cloudlume uses the basic log search, not Logs Insights, which is
billed by the data it scans. The profile needs `logs:FilterLogEvents`.

### Entry points

Press `p` for the internet-facing entry points of the selected account
(or all accounts). Each row gives the reason it is exposed, the public DNS
names that route to it (`via ...`) and what it sends traffic to (`→ ...`).
Rows are flagged when the resource uses a security group open to any
address or is a function URL with no auth. `Enter` opens the resource.

Exposure comes from configuration: load balancer scheme, API endpoint
type, CloudFront enabled, EC2 public IP, RDS `PubliclyAccessible`, S3
bucket policy status, Lambda function URLs, records in public hosted zones,
and security group rules open to `0.0.0.0/0` or `::/0`. Custom API domains,
S3 ACLs and website hosting are not checked yet. Exposure changes show up
in the changes view (`c`).

A link to something that was not scanned (another account, a region not
selected, an external endpoint) is still listed, marked "not scanned".

## Usage

```bash
go install github.com/steamedeo/cloudlume/cmd/cloudlume@latest
cloudlume
```

`cloudlume version` prints the installed version and `cloudlume help` the
usage; the dashboard itself takes no arguments.

Or build from a local clone:

```bash
go build -o cloudlume ./cmd/cloudlume
./cloudlume
```

### Keybindings

| Key | Action |
| --- | --- |
| `↑`/`k`, `↓`/`j` | Move selection in the focused panel |
| `←`/`h`, `→`/`l` | Switch focus between the accounts sidebar and the resource table |
| `Enter` | Open/close the detail view for the selected resource |
| `↑`/`↓` (detail view) | Select a relation |
| `Enter` (detail view) | Follow the selected relation to that resource |
| `Esc` (detail view) | Go back to the previous resource, or close the detail view |
| `PgUp`/`PgDn` (detail view) | Scroll |
| `a` (detail view) | Add a relation by hand |
| `d` (detail view) | Remove the selected manual relation |
| `o` (Lambda detail view) | Show recent error logs; `t` switches the time span |
| `/` | Fuzzy-filter resources in the current tab by name |
| `f`/`Ctrl+F` | Search every account and category; `Enter` opens the result |
| `c` | Show what changed since each account's previous scan |
| `e` | Show the services that could not be read |
| `w` | Show what is wrong right now; `r` checks CloudWatch again |
| `p` | Show the internet-facing entry points |
| `Esc` | Close the detail view, or clear the active filter |
| `Tab`/`Shift+Tab`, `1`-`9` | Switch resource category |
| `0` | List the manual relations; `Enter` opens one, `d` removes it |
| `Enter`/`→` on Settings | Open the settings area |
| `0`-`9`, `Backspace` (settings) | Edit the daily limit under the cursor |
| `Tab` (settings) | Switch between general settings and API usage per day |
| `Space` (settings) | Toggle the account, region or startup scan under the cursor, or change the look back |
| `Enter` (settings) | Save; rescans what the change affects |
| `Esc` (settings) | Discard unsaved changes |
| `r` | Refresh: rescan the selected account, or every account from **All Accounts** and Settings (resources are scanned once at startup, unless turned off in Settings, then only on demand) |
| `s` | Sign in again when the selected account's SSO login expired |
| `q`/`Ctrl+C` | Quit |

### SSO logins

Profiles set up with `aws configure sso` work like any other. When their
login expires, the account shows `login` in the sidebar. Press `s` to sign in
again: cloudlume runs `aws sso login`, which opens the browser, and then
rescans every account that uses the same login. This needs the AWS CLI, which
also stores the login; cloudlume never does. If a profile has both an SSO
login and an access key in `~/.aws/credentials`, the login is used.

### Settings

The **Settings** entry at the bottom of the sidebar opens the settings
area. Choose which accounts to show and which AWS regions to scan there.
Every account is shown, including profiles added later, until you turn it
off; only `us-east-1` is selected until you change it. Settings are stored in a local SQLite database:

| OS | Location |
| --- | --- |
| Windows | `%AppData%\cloudlume\cloudlume.db` |
| macOS | `~/Library/Application Support/cloudlume/cloudlume.db` |
| Linux | `$XDG_CONFIG_HOME/cloudlume/cloudlume.db` (`~/.config/...`) |

Turn off **Scan at startup** to scan only when you press `r`. cloudlume then
opens with the last saved scan, with its date in the header, and changing
accounts or regions waits for the next `r` too.

The same database keeps the last 20 scans of each account: resources,
tags and relations. Scans are only compared when they cover the same
regions, so changing the region selection does not report everything as
added or removed. In the table, `+` marks a resource that is new since the
previous scan and `~` one that changed. Counters that move with traffic
(queue depth, item counts) do not count as changes.

Delete the file to reset every setting and forget the saved scans and
manual relations.

#### Backups

The first startup of each day copies the database to a `backups` folder next
to it, and the 3 newest copies are kept. Set `backups` in the configuration file to keep
more, or `0` to turn them off. To restore one, quit cloudlume, delete
`cloudlume.db-wal` and `cloudlume.db-shm` if they exist, and copy the backup
over `cloudlume.db`.

### Configuration file

Optional. Copy [`cloudlume.example.yaml`](cloudlume.example.yaml) to
`cloudlume.yaml` (working directory) or `~/.cloudlume.yaml` to override
regions per profile, exclude profiles or change how many backups are kept. A per-profile
`regions` entry there takes precedence over the regions picked in Settings.

## Architecture

- [`internal/model`](internal/model/resource.go) — provider-agnostic
  `Resource`/`Account` types every backend normalizes into. A resource
  carries its ARN, tags, aliases (URLs, DNS names, IPs it is known by) and
  `Relations`. [`graph.go`](internal/model/graph.go) resolves relations
  against ARNs and aliases into links in both directions;
  [`snapshot.go`](internal/model/snapshot.go) diffs two scans.
- [`internal/provider`](internal/provider/provider.go) — the `Provider`
  interface (`Accounts`, `FetchResources`) plus a registry. A new cloud
  means implementing this interface and registering it from an `init()`.
  Providers that scan per region also implement `RegionScoped`, which the
  settings page uses to list regions and apply a new selection.
- [`internal/provider/aws`](internal/provider/aws/aws.go) — the AWS
  implementation. Each service group is its own file with
  `fetchX(ctx, scope) ([]model.Resource, error)` functions, registered in
  [`util.go`](internal/provider/aws/util.go) as regional or global
  fetchers. `FetchResources` resolves the account id, runs every fetcher
  concurrently, merges tags, and reports failed services as a
  `model.PartialError`.
- [`internal/settings`](internal/settings/settings.go) — the persisted,
  in-app-editable `Settings` and the storage-agnostic `Repository`
  interface for loading and saving them.
- [`internal/links`](internal/links/links.go) — relations added by hand:
  the kinds to choose from, validation, and the storage-agnostic
  `Repository` interface. Using another database means implementing it and
  changing one line in `cmd/cloudlume/main.go`.
- [`internal/store`](internal/store/store.go) — the local SQLite database
  (pure-Go driver, no CGO): file location, versioned migrations
  (`migrations.go`) and one repository per domain (`settings.go`,
  `snapshots.go`, `links.go`). `backup.go` copies the file at startup.
  New persisted data means appending a migration and adding a repository.
- [`internal/tui`](internal/tui/app.go) — the Bubble Tea dashboard. It only
  talks to `model.Resource`/`model.Account`, so it never changes when a
  provider or resource type is added.

## Styling

Bubble Tea + Lip Gloss, rounded card borders, a LUV-blended gradient
wordmark, status pills, and a single always-visible keybinding legend.
Accent pair: sky blue + violet.
