# Change scanned regions

> The user selects regions on the Settings page and saves them. cloudlume writes the choice to its local database and rescans every account in those regions.

- **Status:** active
- **Trigger:** TUI: Settings row in the sidebar, `Space`/`x` to toggle a region, `Enter`/`s` to save, `Esc` to discard
- **Entry points:** `internal/tui/settings.go:105#Model.handleSettingsKey`
- **Last updated:** 2026-12-06 (bc10593 + working tree, follow-up: refs only)

## Path

```text
Model.handleSettingsKey(Space) -> settingsPage.toggle(region) -> Model.handleSettingsKey(Enter) -> Model.saveSettings(draft) -> Settings.Validate -> saveSettingsCmd -> SettingsRepo.Save(settings) -> DB:settings {scan.regions, updated_at} -> Model.applySavedSettings -> ApplyRegions(regions) -> Model.startFetchAll -> fetchAccountCmd(account) (continues as Scan resources)
  ├─ Provider.AvailableRegions -> newSettingsPage(catalog, saved)
  ├─ if Esc: Model.handleSettingsKey -> draft reset, nothing saved
  ├─ if unchanged or empty selection: Model.saveSettings -> stop, nothing saved
  └─ if save fails: Model.applySavedSettings -> "save failed: ...", nothing applied
```

## Diagram

```mermaid
sequenceDiagram
    actor User
    participant TUI as TUI settings page
    participant Domain as settings package
    participant DB as Local SQLite
    participant Prov as AWS provider
    participant AWS as AWS APIs
    User->>TUI: Space on regions (draft only)
    User->>TUI: Enter
    TUI->>Domain: Validate(draft)
    TUI->>DB: UPSERT settings scan.regions (tx, 5s timeout)
    DB-->>TUI: settingsSavedMsg ok / error
    alt saved
        TUI->>Prov: SetRegions(new regions)
        TUI->>TUI: scanGen++, start fetch for every account
        Prov->>AWS: read-only queries in new regions
    else failed
        TUI-->>User: "save failed: ..." (nothing applied)
    end
```

## Steps

1. **Build the settings page** `internal/tui/settings.go:43#newSettingsPage`
   - Data: region catalog from the provider (`internal/provider/aws/regions.go:47#Provider.AvailableRegions`, a static list of commercial regions) plus the saved settings. A saved region missing from the catalog is still listed so it can be deselected.
2. **Edit the draft** `internal/tui/settings.go:105#Model.handleSettingsKey`
   - Data: region code toggled in an in-memory `draft` map (`internal/tui/settings.go:93#settingsPage.toggle`). `Esc` resets the draft to the saved settings.
   - Notes: nothing is saved or rescanned while editing, so toggling several regions causes one rescan.
3. **Validate the draft** `internal/tui/settings.go:135#Model.saveSettings`
   - Data: draft is normalized (dedupe, sort) and checked with `internal/settings/settings.go:52#Settings.Validate`.
   - Notes: no-op with "no changes to save" if the draft equals the saved settings. An empty selection is rejected. A second save while one is running is ignored.
4. **Persist to SQLite** `internal/store/settings.go:50#SettingsRepo.Save`
   - Data: key `scan.regions`, value JSON array of region codes, upserted into the `settings` table in one transaction with `updated_at`. Called from `internal/tui/settings.go:154#saveSettingsCmd` with a 5 second timeout.
   - Notes: the repository normalizes and validates again before writing. With no repository it reports "no settings database available".
5. **Apply the outcome** `internal/tui/app.go:327#Model.applySavedSettings`
   - Data: on error, shows "save failed: ..." and changes nothing else. On success, stores the new settings in the model, resets the draft, and pushes the regions to the provider via `internal/provider/provider.go:102#ApplyRegions` and `internal/provider/aws/regions.go:54#Provider.SetRegions`.
6. **Rescan every account** `internal/tui/refresh.go:43#Model.startFetchAll`
   - Data: `scanGen` is incremented first, so every account is fetched again even if an older fetch is still running. The scan then follows the same path as [Scan resources](scan-resources.md), steps 7 to 13.
   - Notes: results of fetches started before the save are dropped when they arrive (`internal/tui/app.go:238#Model.Update`). The new region list is a new scan scope (`internal/provider/aws/aws.go:87#Provider.Scope`), so the first scan after the change is saved without a diff (`internal/store/snapshots.go:30#SnapshotRepo.Save`) and the account's previous changes and `+`/`~` marks are cleared. Diffs resume from the second scan with the new regions.

## Data touched

| Store / system | Read | Write | Fields |
|---|---|---|---|
| SQLite `cloudlume.db`: `settings` | ❌ | ✅ | `key = scan.regions`, `value` (JSON region list), `updated_at` |
| AWS provider memory | ❌ | ✅ | `selectedRegions` |
| TUI memory | ✅ | ✅ | `settings`, `settingsPage.draft`, `scanGen`, `inFlight` |
| AWS APIs | ✅ | ❌ | same read-only calls as [Scan resources](scan-resources.md) |
| SQLite `cloudlume.db`: `scans`, `resources`, `edges` | ✅ | ✅ | the rescan is saved as in [Scan resources](scan-resources.md), step 12 |

## Invariants

- New regions are applied and a rescan starts only after the save to SQLite succeeded.
- An empty region selection can never be saved (checked in the TUI and again in the repository).
- A per-profile region override in cloudlume.yaml still takes precedence over the saved regions.
- Results from scans started before the save never overwrite results from the new scan.
- The save writes only the `settings` table; the rescan that follows writes scan snapshots. No AWS resource is modified.
- Changing regions never reports resources outside the old selection as added, or outside the new one as removed.

## Open questions

- None found while tracing. The flow only writes the `scan.regions` key; the key/value table lets new settings be added without a migration.
