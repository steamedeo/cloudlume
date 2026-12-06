<#
.SYNOPSIS
  Prints the call trees from .flowmap/flows.md in the terminal, with colors.

.EXAMPLE
  pwsh -NoProfile -File .flowmap/show-flows.ps1
  pwsh -NoProfile -File .flowmap/show-flows.ps1 scan
  pwsh -NoProfile -File .flowmap/show-flows.ps1 -NoDescriptions
  pwsh -NoProfile -File .flowmap/show-flows.ps1 -NoLines
#>
param(
    [Parameter(Position = 0)]
    [string]$UseCase,
    [string]$FlowsDir = (Join-Path (Get-Location) '.flowmap'),
    [switch]$NoDescriptions,   # calls and files only
    [switch]$NoLines           # show [file] instead of [file:line]
)

$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8

$flowsFile = Join-Path $FlowsDir 'flows.md'
if (-not (Test-Path -LiteralPath $flowsFile)) {
    Write-Host "flowmap: $flowsFile not found. Run 'flowmap init' first." -ForegroundColor Yellow
    exit 1
}

$S      = $PSStyle
$R      = $S.Reset
$cTitle = $S.Bold + $S.Foreground.BrightCyan
$cCall  = $S.Bold + $S.Foreground.BrightWhite
$cRef   = $S.Foreground.Blue
$cDesc  = $S.Foreground.BrightBlack
$cSink  = $S.Foreground.BrightMagenta
$cCond  = $S.Foreground.Yellow

# Collect sections: heading + tree lines.
$sections = [System.Collections.Generic.List[object]]::new()
$current = $null
foreach ($l in Get-Content -LiteralPath $flowsFile -Encoding utf8) {
    if ($l -match '^##\s+(.+)$') {
        $current = [pscustomobject]@{ Name = $Matches[1].Trim(); Lines = [System.Collections.Generic.List[string]]::new() }
        $sections.Add($current)
        continue
    }
    if ($null -ne $current -and $l -match '^\s*-\s') { $current.Lines.Add($l) }
}

if ($UseCase) {
    # Match by name or slug: "scan-resources", "scan resources" and "scan" all work.
    $want = ($UseCase -replace '[-_]', ' ').Trim()
    $selected = @($sections | Where-Object { ($_.Name -replace '[-_]', ' ') -like "*$want*" })
    if ($selected.Count -gt 1) {
        $exact = @($selected | Where-Object { ($_.Name -replace '[-_]', ' ') -eq $want })
        if ($exact.Count -eq 1) { $selected = $exact }
    }
    if ($selected.Count -eq 0) {
        Write-Host "flowmap: no use case matches '$UseCase'. Available:" -ForegroundColor Yellow
        $sections | ForEach-Object { Write-Host "  $($_.Name)" }
        exit 1
    }
}
else {
    $selected = @($sections)
}

# indent, optional label, optional `call`, optional [ref], optional "- description", optional "→ sinks"
$linePattern = '^(\s*)-\s+(if\s[^:`]+:|async:)?\s*(?:`([^`]+)`)?\s*(\[[^\]]+\])?\s*(?:-\s+)?(.*?)\s*(→\s*.+)?$'

foreach ($sec in $selected) {
    Write-Host ''
    Write-Host "$cTitle$($sec.Name)$R"
    Write-Host ''
    foreach ($l in $sec.Lines) {
        $m = [regex]::Match($l, $linePattern)
        if (-not $m.Success) { Write-Host $l; continue }

        $indent = $m.Groups[1].Value
        $label  = $m.Groups[2].Value
        $call   = $m.Groups[3].Value
        $ref    = $m.Groups[4].Value
        $text   = $m.Groups[5].Value
        $sinks  = $m.Groups[6].Value
        $text   = $text -replace '`', ''

        if ($NoLines -and $ref) { $ref = $ref -replace ':\d+\]$', ']' }

        $out = "$indent- "
        if ($label) { $out += "$cCond$label$R " }
        if ($call)  { $out += "$cCall$call$R" }
        if ($ref)   { $out += " $cRef$ref$R" }
        if ($text -and -not $NoDescriptions) {
            # Text without a call (plain condition lines) is shown normally, not dimmed.
            if ($call) { $out += " $cDesc- $text$R" } else { $out += $text }
        }
        elseif ($text -and -not $call) { $out += $text }
        if ($sinks) { $out += " $cSink$sinks$R" }

        Write-Host $out
    }
}
Write-Host ''
