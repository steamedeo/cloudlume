# Data flows

One file per use case, describing how data moves through cloudlume. Each step links to the code it describes.
Behavior changes are logged in [CHANGES.md](CHANGES.md). Check that the code refs still resolve with
`pwsh -NoProfile -File docs/flows/validate-flows.ps1`.

| Use case | File | Trigger | Last changed |
|---|---|---|---|
| Scan resources | [scan-resources.md](scan-resources.md) | CLI launch, `r` key | 2026-12-06 (bc10593 + working tree, follow-up) |
| Change scanned regions | [change-regions.md](change-regions.md) | Settings page, `Enter` to save | 2026-12-06 (bc10593 + working tree, follow-up) |
| Explore scan results | [explore-scan-results.md](explore-scan-results.md) | `f` search, `c` changes, `e` issues, `p` entry points, `Enter` on a resource or relation | 2026-12-06 (bc10593 + working tree) |
