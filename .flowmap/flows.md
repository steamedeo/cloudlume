# Flow map

_Updated 2026-12-06 · bc10593 · 8 features_

## Browse and filter resources

- `Model.handleKey(msg)` [internal/tui/app.go:354] - Routes keys: arrows move sidebar or table, tab and 1-9 switch category, / starts filtering.
  - if focus is sidebar: up/down changes the account (All Accounts, one account, Settings) and resets the view
  - `Model.handleFilterKey(msg)` [internal/tui/app.go:472] - Appends typed text to the filter query; esc clears it, enter keeps it.
  - `Model.visibleResources()` [internal/tui/app.go:509] - Picks resources of the selected account and category tab, sorted by account, region, name.
    - if a filter query is set: `filterResources(resources, query)` [internal/tui/filter.go:13] - Fuzzy-matches resource names and orders results by relevance.
- `Model.View()` [internal/tui/view.go:9] - Draws the loading screen until the first scan settles, then the dashboard.
  - `Model.renderMain(width, height)` [internal/tui/main.go:125] - Draws category tabs, filter bar and the resource table. → UI:resource table

## Change scanned regions

- `Model.handleSettingsKey(msg)` [internal/tui/settings.go:105] - On the Settings page: moves the cursor, toggles regions, discards or saves the draft.
  - `settingsPage.toggle()` [internal/tui/settings.go:93] - Flips the region under the cursor in the unsaved draft.
  - if esc: `settingsPage.reset(saved)` [internal/tui/settings.go:61] - Throws away draft edits and reloads the saved selection.
  - `Model.saveSettings()` [internal/tui/settings.go:135] - Stops if nothing changed or no region is selected, else starts saving.
    - `Settings.Validate()` [internal/settings/settings.go:52] - Rejects a selection with zero regions.
    - async: `saveSettingsCmd(repo, settings)` [internal/tui/settings.go:154] - Saves the draft in the background with a 5 second timeout.
      - `SettingsRepo.Save(ctx, settings)` [internal/store/settings.go:50] - Validates again and upserts each setting in one transaction. → DB:settings
- `Model.applySavedSettings(msg)` [internal/tui/app.go:327] - On success pushes new regions to providers and rescans every account; on failure shows the error.
  - `provider.ApplyRegions(providers, regions)` [internal/provider/provider.go:102] - Hands the selected regions to every region-aware provider.
    - `Provider.SetRegions(codes)` [internal/provider/aws/regions.go:54] - Replaces the AWS provider's region list under a lock.
  - `Model.startFetchAll()` [internal/tui/refresh.go:43] - Bumps the scan generation and rescans all accounts (see Scan resources).

## Explore resource relations

- `Model.handleKey(msg)` [internal/tui/app.go:354] - On enter in the table opens the selected resource's detail view.
  - `Model.handleDetailKey(key)` [internal/tui/detail.go:241] - Moves between relations, follows one on enter, goes back on esc.
    - `Model.detailLinks(resource)` [internal/tui/detail.go:20] - Lists what the resource depends on, then what uses it.
      - `Graph.Outgoing(key)` [internal/model/graph.go:126] - Returns relations pointing from the resource to others.
      - `Graph.Incoming(key)` [internal/model/graph.go:134] - Returns relations pointing at the resource.
    - if a related resource was scanned: `Model.jumpTo(key)` [internal/tui/index.go:93] - Selects that resource in its tab and account, opening its detail view.
    - if esc with history: `Model.jumpTo(key)` (see above)
  - `Model.renderDetailView(resources, width, height)` [internal/tui/detail.go:162] - Draws the resource's fields, change marker and relation list. → UI:detail view

## Find internet entry points

- `Model.handleKey(msg)` [internal/tui/app.go:354] - Key p opens the entry points overlay.
  - `Model.openOverlay(overlayEntryPoints)` [internal/tui/overlay.go:123] - Opens the overlay and builds its rows.
    - `Model.entryPointItems()` [internal/tui/entrypoints.go:32] - Groups exposed resources of the selected account by kind, from DNS inward.
      - `Model.entryPointRow(resource, showAccount)` [internal/tui/entrypoints.go:81] - Says why it is exposed, which DNS names reach it, what it forwards to; warns on no-auth or open security groups.
        - `Graph.Incoming(key)` [internal/model/graph.go:134] - Finds DNS records routing to it and resources it secures.
        - `Graph.Outgoing(key)` [internal/model/graph.go:126] - Finds targets it routes to or invokes and its security groups.
  - `Model.handleOverlayKey(msg)` [internal/tui/overlay.go:155] - Moves the cursor; enter jumps to the resource, esc or q closes.
    - `Model.jumpTo(key)` [internal/tui/index.go:93] - Selects the resource and opens its detail view.
  - `Model.renderOverlayMain(width, height)` [internal/tui/overlay.go:276] - Draws the grouped list. → UI:entry points overlay

## Global search

- `Model.handleKey(msg)` [internal/tui/app.go:354] - Keys f or ctrl+f close the detail view and open search.
  - `Model.openOverlay(overlaySearch)` [internal/tui/overlay.go:123] - Opens an empty search over every account and category.
  - `Model.handleOverlayKey(msg)` [internal/tui/overlay.go:155] - Builds the query from typed keys; enter jumps to the selected hit.
    - `searchResources(all, query)` [internal/tui/overlay.go:38] - Ranks matches on name, id, ARN, aliases, exposure, tags and details, then fuzzy names.
      - `matchResource(resource, query)` [internal/tui/overlay.go:83] - Scores one resource: exact matches first, then substring by field.
    - `Model.jumpTo(key)` [internal/tui/index.go:93] - Selects the hit in its tab and opens its detail view.
  - `Model.renderSearchResults(width, height)` [internal/tui/overlay.go:315] - Lists hits with the field that matched. → UI:search overlay

## Review changes since last scan

- `Model.handleKey(msg)` [internal/tui/app.go:354] - Key c opens the changes overlay.
  - `Model.openOverlay(overlayChanges)` [internal/tui/overlay.go:123] - Opens the overlay and builds its rows.
    - `Model.changeItems()` [internal/tui/overlay.go:210] - Lists added, changed and removed resources per account since its previous scan.
  - `Model.handleOverlayKey(msg)` [internal/tui/overlay.go:155] - Moves the cursor; enter jumps to an added or changed resource.
    - `Model.jumpTo(key)` [internal/tui/index.go:93] - Selects the resource and opens its detail view.
  - `Model.renderListItems(width, height, empty)` [internal/tui/overlay.go:347] - Draws the colored change rows. → UI:changes overlay
- `Model.rebuildIndex()` [internal/tui/index.go:37] - After each scan marks new (+) and changed (~) resources for the table.

## Review scan issues

- `Model.handleKey(msg)` [internal/tui/app.go:354] - Key e opens the issues overlay.
  - `Model.openOverlay(overlayIssues)` [internal/tui/overlay.go:123] - Opens the overlay and builds its rows.
    - `Model.issueItems()` [internal/tui/overlay.go:257] - Lists per account the services that failed and the regions skipped on purpose.
  - `Model.renderListItems(width, height, empty)` [internal/tui/overlay.go:347] - Draws failures in amber and skipped regions dimmed. → UI:issues overlay

## Scan resources

- `run()` [cmd/cloudlume/main.go:26] - Loads config, opens the local database, loads saved settings and scans, starts the TUI.
  - `config.Load()` [internal/config/config.go:34] - Reads region overrides and excluded profiles from cloudlume.yaml if present. → FILE:cloudlume.yaml
  - `store.Open(ctx, path)` [internal/store/store.go:41] - Opens or creates the SQLite file and runs migrations. → DB:cloudlume.db
  - `SettingsRepo.Load(ctx)` [internal/store/settings.go:25] - Reads saved regions, defaulting to us-east-1. → DB:settings
  - `SnapshotRepo.Latest(ctx)` [internal/store/snapshots.go:104] - Loads every account's newest saved scan for an instant start. → DB:scans, DB:resources, DB:edges
  - `provider.ApplyRegions(providers, regions)` [internal/provider/provider.go:102] - Scopes the AWS provider to the saved regions.
- `Model.Init()` [internal/tui/app.go:168] - Starts account discovery, which triggers the first scan.
  - async: `discoverAccountsCmd(providers)` [internal/tui/app.go:184] - Collects accounts from every provider, ignoring providers that fail.
    - `Provider.Accounts(ctx)` [internal/provider/aws/aws.go:47] - Turns each local AWS profile not excluded in config into an account.
      - `discoverProfiles()` [internal/provider/aws/profiles.go:15] - Reads profile names only from the AWS config and credentials files. → FILE:~/.aws/config, FILE:~/.aws/credentials
- `Model.Update(accountsMsg)` [internal/tui/app.go:238] - Stores accounts, shows cached scans, starts one fetch per account.
  - `Model.applyCached()` [internal/tui/index.go:11] - Shows each discovered account's saved scan until its live scan lands.
  - `Model.startFetchAll()` [internal/tui/refresh.go:43] - Starts a fetch per account not already fetching; also run by the r key.
    - async: `fetchAccountCmd(providers, snapshots, account, gen)` [internal/tui/app.go:203] - Scans one account with a 2 minute timeout and saves the result.
      - `Provider.FetchResources(ctx, account)` [internal/provider/aws/aws.go:125] - Resolves identity, drops disabled regions, runs every service fetcher and tag lookup concurrently. → EXT:AWS
        - `callerAccountID(ctx, cfg)` [internal/provider/aws/util.go:116] - Gets the account id using local credentials🔒. → EXT:AWS STS
        - `enabledRegions(ctx, cfg)` [internal/provider/aws/util.go:163] - Lists regions the account has enabled, nil if not permitted. → EXT:AWS EC2
        - if a service fails: `summarizeFailures(failures)` [internal/provider/aws/aws.go:262] - Condenses failures into readable lines returned as a partial error.
      - if success or partial: `SnapshotRepo.Save(ctx, snapshot)` [internal/store/snapshots.go:30] - Diffs against the previous same-scope scan, stores the new one, keeps the latest 20. → DB:scans, DB:resources, DB:edges
- `Model.Update(resourcesMsg)` [internal/tui/app.go:238] - Drops stale-generation results, sets account health and issues, stores resources and diff.
  - `Model.rebuildIndex()` [internal/tui/index.go:37] - Flattens all resources, rebuilds the relation graph and change markers. → UI:resource table
