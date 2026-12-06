<#
.SYNOPSIS
  Checks that every code reference in docs/flows/*.md still points to real code.

.DESCRIPTION
  References use the form `path/to/file.ext:LINE#symbol` (inside backticks).
  For each one it checks:
    - the file exists                         -> ERROR if not
    - the symbol appears in the file          -> ERROR if not
    - the symbol appears near LINE (+/- Window) -> WARN "moved" if not
  Exit code 1 if any ERROR, else 0.

.EXAMPLE
  pwsh -NoProfile -File docs/flows/validate-flows.ps1
#>
param(
    [string]$FlowsDir = (Join-Path (Get-Location) 'docs/flows'),
    [string]$RepoRoot = (Get-Location).Path,
    [int]$Window = 15
)

$ErrorActionPreference = 'Stop'

if (-not (Test-Path $FlowsDir)) {
    Write-Host "flowmap: no flows folder at $FlowsDir" -ForegroundColor Yellow
    exit 0
}

$pattern = '`([^`\s:]+):(\d+)#([A-Za-z_$][\w$.]*)`'
$errors = 0
$warnings = 0
$checked = 0
$fileCache = @{}

foreach ($md in Get-ChildItem -Path $FlowsDir -Filter '*.md' -File) {
    $lineNo = 0
    foreach ($text in Get-Content -LiteralPath $md.FullName) {
        $lineNo++
        foreach ($m in [regex]::Matches($text, $pattern)) {
            $checked++
            $relPath = $m.Groups[1].Value
            $refLine = [int]$m.Groups[2].Value
            $symbol  = $m.Groups[3].Value
            $leaf    = ($symbol -split '\.')[-1]
            $where   = "$($md.Name):$lineNo"

            $full = Join-Path $RepoRoot $relPath
            if (-not (Test-Path -LiteralPath $full -PathType Leaf)) {
                Write-Host "ERROR  $where  file not found: $relPath" -ForegroundColor Red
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
                Write-Host "ERROR  $where  symbol '$symbol' not found in $relPath" -ForegroundColor Red
                $errors++
                continue
            }

            $near = $hits | Where-Object { [math]::Abs($_ - $refLine) -le $Window }
            if (-not $near) {
                $closest = $hits | Sort-Object { [math]::Abs($_ - $refLine) } | Select-Object -First 1
                Write-Host "WARN   $where  '$symbol' moved: ${relPath}:$refLine -> line $closest" -ForegroundColor Yellow
                $warnings++
            }
        }
    }
}

$color = if ($errors) { 'Red' } elseif ($warnings) { 'Yellow' } else { 'Green' }
Write-Host "flowmap: $checked refs checked, $errors errors, $warnings warnings" -ForegroundColor $color
if ($errors) { exit 1 } else { exit 0 }
