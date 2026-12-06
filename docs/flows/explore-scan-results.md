# Explore scan results

> The user searches, reviews changes, issues and internet entry points, and follows relations between resources. Everything is read from the scan results already in memory; nothing is fetched or saved.

- **Status:** active
- **Trigger:** TUI keys on the dashboard: `f`/`Ctrl+F` search, `c` changes, `e` issues, `p` internet entry points, `Enter` on a resource to open its detail view, then `Enter` on a relation to follow it
- **Entry points:** `internal/tui/app.go:354#Model.handleKey`, `internal/tui/overlay.go:155#Model.handleOverlayKey`, `internal/tui/detail.go:241#Model.handleDetailKey`
- **Last updated:** 2026-12-06 (bc10593 + working tree)

## Path

```text
Model.Update(scan result or cached snapshot) -> Model.rebuildIndex -> m.all, BuildGraph(all), m.marks
Model.handleKey(f|c|e|p) -> Model.openOverlay(kind) -> Model.changeItems | Model.issueItems | Model.entryPointItems | (search: no items)
  -> Model.handleOverlayKey(typing) -> searchResources(m.all, query) -> matchResource / fuzzy name match
  -> Model.handleOverlayKey(Enter) -> Model.jumpTo(resource key) -> detail view open
Model.handleKey(Enter on table row) -> detail view open -> Model.detailLinks(r) -> Graph.Outgoing / Graph.Incoming
  -> Model.handleDetailKey(Enter on relation) -> Model.jumpTo(related key), history += current key
  -> Model.handleDetailKey(Esc) -> Model.jumpTo(last history key) or Model.closeDetail
  ├─ if the key is not in the graph or not in any tab: Model.jumpTo -> returns false, view unchanged
  ├─ if the relation points at something not scanned: Model.handleDetailKey -> stays, nothing to follow
  └─ Esc / q / the same key again in a list overlay: Model.closeOverlay
```

## Diagram

```mermaid
sequenceDiagram
    actor User
    participant Keys as TUI key handling
    participant Overlay as Overlay views
    participant Index as In-memory index (all, graph, diffs, issues)
    participant Detail as Detail view
    Note over Index: rebuilt after every scan result or cached snapshot
    User->>Keys: f / c / e / p
    Keys->>Overlay: openOverlay(kind)
    Overlay->>Index: build rows (changes, issues, exposed resources) or search all resources
    Index-->>Overlay: rows with resource keys
    User->>Overlay: Enter on a row
    Overlay->>Index: jumpTo(key): graph.Get, pick tab and account
    Overlay->>Detail: open detail for the resource
    User->>Detail: Enter on a relation
    Detail->>Index: graph.Outgoing / Incoming, jumpTo(related key)
    Detail-->>User: related resource, Esc walks back the history
```

## Steps

1. **Build the in-memory index** `internal/tui/index.go:37#Model.rebuildIndex`
   - Data: every account's resources flattened into `m.all`, a relation graph over them (`internal/model/graph.go:32#BuildGraph`), and `+`/`~` marks from each account's diff. Runs after a cached snapshot is shown (`internal/tui/index.go:11#Model.applyCached`) and after each live scan result (`internal/tui/app.go:238#Model.Update`), so it works offline on the last saved scan.
   - Notes: the graph resolves each relation target by ARN or alias (queue URL, DNS name, endpoint host). Targets that resolve to nothing stay as plain references ("not scanned"). The first resource to claim an alias wins.
2. **Open a view** `internal/tui/app.go:354#Model.handleKey`
   - Data: the key picks the view; `internal/tui/overlay.go:123#Model.openOverlay` builds its rows once, at open time.
   - Notes: overlays take the keyboard before anything else, including the detail view and settings keys. `f` closes the detail view first.
3. **Search every account** `internal/tui/overlay.go:38#searchResources`
   - Data: the query is matched against name, id, ARN, aliases (URLs, DNS names, IPs), the exposure reason, tag keys and values, and detail values, across all accounts and categories (`internal/tui/overlay.go:83#matchResource`). Names that do not match as text get a fuzzy match. Results are ranked (exact, then substring by field, then fuzzy) and capped at 200.
   - Notes: recomputed on every keystroke and redraw. The query never leaves the process.
4. **List changes since the previous scan** `internal/tui/overlay.go:210#Model.changeItems`
   - Data: per account, the diff stored by the last save (see [Scan resources](scan-resources.md), step 12): added (`+`), changed (`~`, with changed fields or status transition) and removed (`-`) resources.
   - Notes: removed resources have no key, so they cannot be opened.
5. **List services that could not be read** `internal/tui/overlay.go:257#Model.issueItems`
   - Data: per account, failure messages and skipped regions recorded when the scan result arrived (`internal/tui/app.go:238#Model.Update`).
   - Notes: these rows have no key and only inform.
6. **List internet entry points** `internal/tui/entrypoints.go:32#Model.entryPointItems`
   - Data: every resource with a non-empty `Exposure` in the selected account (or all accounts), grouped from the outside in: public DNS names, CDN, APIs, load balancers, Lambda function URLs, instances with public IPs, databases, buckets, open security groups, other. Each row adds the DNS names that route to it, what it sends traffic to and any attached open security group (`internal/tui/entrypoints.go:81#Model.entryPointRow`).
   - Notes: a row is highlighted as a warning when the exposure says `auth NONE` or the resource uses a security group open to any address. Scans saved before exposure data existed show an empty list.
7. **Jump to a resource** `internal/tui/index.go:93#Model.jumpTo`
   - Data: a resource key. The resource is looked up in the graph, its category tab selected, the account view kept (All Accounts stays, a single account switches to the resource's own account) and the table filter cleared, then its detail view opens.
   - Notes: if the resource is no longer scanned or not visible, the whole model is restored and nothing changes. Used by overlay `Enter` (`internal/tui/overlay.go:155#Model.handleOverlayKey`) and by following relations.
8. **Show details and follow relations** `internal/tui/detail.go:241#Model.handleDetailKey`
   - Data: fields, exposure reason, tags and relations of the resource (`internal/tui/detail.go:41#Model.detailLines`), with relations split into "Depends on" and "Used by" from `internal/model/graph.go:126#Graph.Outgoing` and `internal/model/graph.go:134#Graph.Incoming`. `Enter` on a relation jumps to the related resource and pushes the current key on a history stack; `Esc` pops it.
   - Notes: relations to things not scanned (another account, an unselected region, the internet) are shown dimmed and cannot be followed.

## Data touched

| Store / system | Read | Write | Fields |
|---|---|---|---|
| TUI memory: `byAccount`, `all`, `graph`, `marks` | ✅ | ✅ | resources rebuilt from scan results; `marks` = `+`/`~` per key |
| TUI memory: `diffs`, `issues`, `notes` | ✅ | ❌ | per-account changes, failures, skipped regions |
| TUI memory: view state | ✅ | ✅ | `overlay`, `overlayQuery`, `overlayItems`, `overlayCursor`, `cursor`, `tabIndex`, `sidebarIndex`, `detailOpen`, `linkCursor`, `history`, `filterQuery` |
| Resource fields shown | ✅ | ❌ | name, id, ARN, aliases (IPs, endpoints, DNS names), exposure, tags, detail values (may include IAM trust principals and stack outputs) |
| SQLite `cloudlume.db` | ❌ | ❌ | not used by this flow |
| AWS APIs | ❌ | ❌ | not used by this flow |

## Invariants

- This flow makes no AWS calls and no database reads or writes. It only reads what the last scan or cached snapshot put in memory.
- Search, overlays and the detail view never change resource data; they only change what is selected and shown.
- A jump to a resource that is not scanned or not visible leaves the view exactly as it was.
- Search covers every account and category regardless of the selected account, tab or table filter.
- The entry points view follows the selected account; with All Accounts it lists every account.

## Open questions

- List overlay rows (changes, issues, entry points) are built when the overlay opens. If a scan lands while one is open, the list stays as it was until it is closed and opened again. Search is not affected because it is recomputed on every keystroke.
- `searchResources` runs on every redraw and keystroke over all resources. Fine for typical accounts, possibly slow with very large inventories (unverified: no benchmark found).
