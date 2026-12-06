<#
.SYNOPSIS
  Checks that every `call` [path:line] ref in .flowmap/flows.md still points to real code.

.DESCRIPTION
  For each tree line with a ref it checks:
    - the file exists                              -> ERROR if not
    - the function name appears in the file        -> ERROR if not
    - it appears near LINE (+/- Window)            -> WARN "moved" if not
  Exit code 1 if any ERROR, else 0.

.EXAMPLE
  pwsh -NoProfile -File .flowmap/validate-flows.ps1
#>
param(
    [string]$FlowsDir = (Join-Path (Get-Location) '.flowmap'),
    [string]$RepoRoot = (Get-Location).Path,
    [int]$Window = 15
)

$ErrorActionPreference = 'Stop'

$flowsFile = Join-Path $FlowsDir 'flows.md'
if (-not (Test-Path -LiteralPath $flowsFile)) {
    Write-Host "flowmap: $flowsFile not found" -ForegroundColor Yellow
    exit 0
}

# `call(params)` [path/to/file.go:123]
$pattern = '`([^`]+)`\s*\[([^\]\s]+?):(\d+)\]'
$errors = 0
$warnings = 0
$checked = 0
$fileCache = @{}
$lineNo = 0

foreach ($text in Get-Content -LiteralPath $flowsFile -Encoding utf8) {
    $lineNo++
    foreach ($m in [regex]::Matches($text, $pattern)) {
        $checked++
        $call    = $m.Groups[1].Value
        $relPath = $m.Groups[2].Value
        $refLine = [int]$m.Groups[3].Value

        # "Provider.FetchResources(account, x)" -> "FetchResources"
        $name = ($call -split '\(')[0].Trim()
        $leaf = ($name -split '\.')[-1]
        $where = "flows.md:$lineNo"

        $full = Join-Path $RepoRoot $relPath
        if (-not (Test-Path -LiteralPath $full -PathType Leaf)) {
            Write-Host "ERROR  $where  file not found: $relPath ($name)" -ForegroundColor Red
            $errors++
            continue
        }

        if (-not $fileCache.ContainsKey($full)) {
            $fileCache[$full] = @(Get-Content -LiteralPath $full)
        }
        $src = $fileCache[$full]

        $symRegex = '(?<![\w$])' + [regex]::Escape($leaf) + '(?![\w$])'
        $hits = @()
        for ($i = 0; $i -lt $src.Count; $i++) {
            if ($src[$i] -match $symRegex) { $hits += ($i + 1) }
        }

        if ($hits.Count -eq 0) {
            Write-Host "ERROR  $where  '$name' not found in $relPath" -ForegroundColor Red
            $errors++
            continue
        }

        $near = $hits | Where-Object { [math]::Abs($_ - $refLine) -le $Window }
        if (-not $near) {
            $closest = $hits | Sort-Object { [math]::Abs($_ - $refLine) } | Select-Object -First 1
            Write-Host "WARN   $where  '$name' moved: ${relPath}:$refLine -> line $closest" -ForegroundColor Yellow
            $warnings++
        }
    }
}

$color = if ($errors) { 'Red' } elseif ($warnings) { 'Yellow' } else { 'Green' }
Write-Host "flowmap: $checked refs checked, $errors errors, $warnings warnings" -ForegroundColor $color
if ($errors) { exit 1 } else { exit 0 }
