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
  view per resource.

## Resources covered

| Category | Resources |
| --- | --- |
| EC2 | Instances |
| Lambda | Functions |
| Databases | RDS instances, DynamoDB tables |
| Storage | S3 buckets |
| Networking | CloudFront distributions |

## Usage

```bash
go install github.com/steamedeo/cloudlume/cmd/cloudlume@latest
cloudlume
```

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
| `/` | Fuzzy-filter resources in the current tab by name |
| `Esc` | Close the detail view, or clear the active filter |
| `Tab`/`Shift+Tab`, `1`-`5` | Switch resource category |
| `Enter`/`→` on Settings | Open the settings area |
| `Space` (settings) | Toggle the region under the cursor |
| `Enter` (settings) | Save and rescan every account in the selected regions |
| `Esc` (settings) | Discard unsaved changes |
| `r` | Refresh: rescan every account (resources are scanned once at startup, then only on demand) |
| `q`/`Ctrl+C` | Quit |

### Settings

The **Settings** entry at the bottom of the sidebar opens the settings
area. Choose which AWS regions to scan there. Only `us-east-1` is selected
until you change it. Settings are stored in a local SQLite database:

| OS | Location |
| --- | --- |
| Windows | `%AppData%\cloudlume\cloudlume.db` |
| macOS | `~/Library/Application Support/cloudlume/cloudlume.db` |
| Linux | `$XDG_CONFIG_HOME/cloudlume/cloudlume.db` (`~/.config/...`) |

Delete the file to reset every setting to its default.

### Configuration file

Optional. Copy [`cloudlume.example.yaml`](cloudlume.example.yaml) to
`cloudlume.yaml` (working directory) or `~/.cloudlume.yaml` to override
regions per profile or exclude profiles. A per-profile
`regions` entry there takes precedence over the regions picked in Settings.

## Architecture

- [`internal/model`](internal/model/resource.go) — provider-agnostic
  `Resource`/`Account` types every backend normalizes into.
- [`internal/provider`](internal/provider/provider.go) — the `Provider`
  interface (`Accounts`, `FetchResources`) plus a registry. A new cloud
  means implementing this interface and registering it from an `init()`.
  Providers that scan per region also implement `RegionScoped`, which the
  settings page uses to list regions and apply a new selection.
- [`internal/provider/aws`](internal/provider/aws/aws.go) — the AWS
  implementation. Each service is its own file
  (`ec2.go`, `lambda.go`, `database.go`, `dynamodb.go`, `storage.go`,
  `networking.go`) with a
  `fetchX(ctx, cfg, account, region) []model.Resource` function.
- [`internal/settings`](internal/settings/settings.go) — the persisted,
  in-app-editable `Settings` and the storage-agnostic `Repository`
  interface for loading and saving them.
- [`internal/store`](internal/store/store.go) — the local SQLite database
  (pure-Go driver, no CGO): file location, versioned migrations
  (`migrations.go`) and one repository per domain (`settings.go`).
  New persisted data means appending a migration and adding a repository.
- [`internal/tui`](internal/tui/app.go) — the Bubble Tea dashboard. It only
  talks to `model.Resource`/`model.Account`, so it never changes when a
  provider or resource type is added.

## Styling

Bubble Tea + Lip Gloss, rounded card borders, a LUV-blended gradient
wordmark, status pills, and a single always-visible keybinding legend.
Accent pair: sky blue + violet.
