param([Parameter(ValueFromRemainingArguments = $true)][string[]]$Arguments)
$ErrorActionPreference = 'Stop'

# BEGIN inventory emitter (identical in every adapter of this repository; see conformance/)
# The inventory report (docs/adr-inventory.md in webong/ext). Add-InventoryScope
# and Add-InventoryInstallation enforce the contract's bounds: anything over one
# is left out and its scope becomes partial, and so is a record with an empty or
# over-long field or a control character.
$script:InventoryScopes = New-Object System.Collections.Generic.List[object]
$script:InventoryRecords = New-Object System.Collections.Generic.List[object]
$script:InventoryIds = @{}
$script:InventoryBytes = 0
$script:InventoryStarted = Get-Date

function Test-InventoryField([string]$Value) {
    return [bool]($Value -and [System.Text.Encoding]::UTF8.GetByteCount($Value) -le 1024 -and $Value -notmatch '[\x00-\x1f\x7f]')
}
# A scan stops at 25 seconds, short of the contract's 30, and marks what it did
# not finish partial.
function Test-InventoryLate { return ((Get-Date) - $script:InventoryStarted).TotalSeconds -ge 25 }
function Get-InventoryScope([string]$Id) {
    foreach ($scope in $script:InventoryScopes) { if ($scope.id -eq $Id) { return $scope } }
    return $null
}
function Add-InventoryScope([string]$Id, [string]$Kind, [string]$Location, [string]$State, [string]$Reason) {
    if ($script:InventoryScopes.Count -ge 64 -or -not (Test-InventoryField $Id) -or (Get-InventoryScope $Id)) { return }
    $scope = [ordered]@{ id = $Id; kind = $Kind }
    if (Test-InventoryField $Location) { $scope.location = $Location }
    $coverage = [ordered]@{ state = $State }
    if ($Reason) { $coverage.reason = $Reason }
    $scope.coverage = $coverage
    $scope.observed_at = (Get-Date).ToUniversalTime().ToString("yyyy-MM-dd'T'HH:mm:ss'Z'")
    $script:InventoryScopes.Add($scope)
}
function Set-InventoryPartial([string]$Id) {
    $scope = Get-InventoryScope $Id
    if ($scope -and $scope.coverage.state -eq 'complete') { $scope.coverage.state = 'partial' }
}
function Add-InventoryInstallation([string]$Scope, [string]$Id, [string]$Kind, [string]$Package, [string]$Version, [string]$Source, $Requested, $Attributes, $Programs) {
    $declared = Get-InventoryScope $Scope
    if (-not $declared -or @('complete', 'partial') -notcontains $declared.coverage.state) { return }
    if (-not (Test-InventoryField $Id) -or -not (Test-InventoryField $Kind) -or -not (Test-InventoryField $Package) -or
        ($Version -and -not (Test-InventoryField $Version)) -or ($Source -and -not (Test-InventoryField $Source))) { Set-InventoryPartial $Scope; return }
    $key = "$Scope`n$Id"
    if ($script:InventoryIds.ContainsKey($key)) { return }
    if ($script:InventoryRecords.Count -ge 20000) { Set-InventoryPartial $Scope; return }
    $record = [ordered]@{ id = $Id; scope = $Scope; kind = $Kind; package = $Package }
    if ($Version) { $record.version = $Version }
    if ($Source -or $null -ne $Requested) {
        $provenance = [ordered]@{}
        if ($Source) { $provenance.source = $Source }
        if ($null -ne $Requested) { $provenance.requested = [bool]$Requested }
        $record.provenance = $provenance
    }
    $list = New-Object System.Collections.Generic.List[string]
    foreach ($program in @($Programs)) {
        if (-not $program -or $list.Contains([string]$program)) { continue }
        if (-not (Test-InventoryField $program) -or $program -notmatch '^([A-Za-z]:[\\/]|/)') { Set-InventoryPartial $Scope; continue }
        if ($list.Count -ge 256) { Set-InventoryPartial $Scope; break }
        $list.Add([string]$program)
    }
    if ($list.Count) { $record.programs = $list.ToArray() }
    if ($Attributes) {
        $kept = [ordered]@{}
        foreach ($name in $Attributes.Keys) {
            $value = $Attributes[$name]
            if ($value -is [bool]) { $kept[$name] = $value } elseif (Test-InventoryField ([string]$value)) { $kept[$name] = [string]$value }
        }
        if ($kept.Count) { $record.attributes = $kept }
    }
    $size = [System.Text.Encoding]::UTF8.GetByteCount(($record | ConvertTo-Json -Compress -Depth 4))
    if ($script:InventoryBytes + $size -gt 3900000) { Set-InventoryPartial $Scope; return }
    $script:InventoryBytes += $size + 1
    $script:InventoryIds[$key] = $true
    $script:InventoryRecords.Add($record)
}
function Write-InventoryReport {
    $report = [ordered]@{ version = 1; scopes = $script:InventoryScopes.ToArray(); installations = $script:InventoryRecords.ToArray(); instances = @() }
    $report | ConvertTo-Json -Compress -Depth 6
}
function Test-InventoryReadable([string]$Path) {
    try { $null = Get-ChildItem -LiteralPath $Path -Force -ErrorAction Stop | Select-Object -First 1; return $true } catch { return $false }
}
# END inventory emitter


# Homebrew does not run on Windows, so this adapter reports nothing there.
$operation = if ($Arguments.Count) { $Arguments[0] } else { '' }
switch ($operation) {
    'list' { exit 0 }
    'observe' { '{"version":1,"contexts":[]}'; exit 0 }
    'programs' { '{"version":1,"programs":[]}'; exit 0 }
    'inventory' { Add-InventoryScope 'prefix' 'system' '' 'unsupported' 'unsupported'; Write-InventoryReport; exit 0 }
    'validate' { [Console]::Error.WriteLine('homebrew: Homebrew is not installed'); exit 1 }
    'doctor' { [Console]::Error.WriteLine('homebrew: Homebrew is not installed'); exit 127 }
    'run' { [Console]::Error.WriteLine('homebrew: Homebrew is not installed'); exit 127 }
    default { exit 2 }
}
