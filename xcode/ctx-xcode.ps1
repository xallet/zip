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

# BEGIN claims emitter (identical in every claiming adapter of this repository; see conformance/)
# The claims report (docs/adr-resolve.md in webong/ext). Read-ClaimInstallations
# returns the inventory installations ext passes on stdin to the claims
# operation, and Add-Claim enforces the contract's bounds: a claim over one, or
# with an invalid field, is left out and the coverage becomes partial.
$script:ClaimsCoverage = [ordered]@{ state = 'complete' }
$script:ClaimRecords = New-Object System.Collections.Generic.List[object]
$script:ClaimIds = @{}
$script:ClaimBytes = 0

function Test-ClaimField([string]$Value) {
    return [bool]($Value -and [System.Text.Encoding]::UTF8.GetByteCount($Value) -le 1024 -and $Value -notmatch '[\x00-\x1f\x7f]')
}
function Test-ClaimPath([string]$Value) { return [bool]((Test-ClaimField $Value) -and $Value -match '^([A-Za-z]:[\\/]|/)') }
function Set-ClaimsCoverage([string]$State, [string]$Reason) {
    $coverage = [ordered]@{ state = $State }
    if ($Reason) { $coverage.reason = $Reason }
    $script:ClaimsCoverage = $coverage
}
function Set-ClaimsPartial { if ($script:ClaimsCoverage.state -eq 'complete') { $script:ClaimsCoverage.state = 'partial' } }
function Read-ClaimInstallations {
    $text = [Console]::In.ReadToEnd()
    if (-not $text -or -not $text.Trim()) { return @() }
    try { $document = $text | ConvertFrom-Json } catch { Set-ClaimsPartial; return @() }
    return @($document.installations | Where-Object { $null -ne $_ })
}
function Add-Claim([string]$Id, [string]$Installation, [string]$Capability, [string]$Version, [string]$Reported, $Environment, $Path, $Programs, $Attributes) {
    if (@('complete', 'partial') -notcontains $script:ClaimsCoverage.state -or $script:ClaimIds.ContainsKey($Id)) { return }
    if (-not (Test-ClaimField $Id) -or -not (Test-ClaimField $Installation) -or $Capability -cnotmatch '^[a-z][a-z0-9-]*$' -or $Capability.Length -gt 128 -or
        $Version -notmatch '^(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*))*$' -or ($Reported -and -not (Test-ClaimField $Reported)) -or
        $script:ClaimRecords.Count -ge 20000) { Set-ClaimsPartial; return }
    $variables = [ordered]@{}
    foreach ($name in @($Environment.Keys)) {
        $value = [string]$Environment[$name]
        if ($name -cnotmatch '^[A-Za-z_][A-Za-z0-9_]*$' -or -not (Test-ClaimField $value)) { Set-ClaimsPartial; return }
        $variables[$name] = $value
    }
    $paths = New-Object System.Collections.Generic.List[string]
    foreach ($item in @($Path)) {
        if (-not (Test-ClaimPath $item)) { Set-ClaimsPartial; return }
        $paths.Add([string]$item)
    }
    $tools = [ordered]@{}
    foreach ($name in @($Programs.Keys)) {
        $value = [string]$Programs[$name]
        if ($name -cnotmatch '^[A-Za-z0-9._+-]+$' -or $name -eq '.' -or $name -eq '..' -or -not (Test-ClaimPath $value)) { Set-ClaimsPartial; return }
        $tools[$name] = $value
    }
    $record = [ordered]@{ id = $Id; installation = $Installation; capability = $Capability; version = $Version }
    if ($Reported) { $record.reported_version = $Reported }
    $record.binding = [ordered]@{ env = $variables; path = $paths.ToArray(); programs = $tools }
    if ($Attributes -and $Attributes.Count) {
        $kept = [ordered]@{}
        foreach ($name in $Attributes.Keys) {
            $value = $Attributes[$name]
            if ($value -is [bool]) { $kept[$name] = $value } elseif (Test-ClaimField ([string]$value)) { $kept[$name] = [string]$value }
        }
        if ($kept.Count) { $record.attributes = $kept }
    }
    $size = [System.Text.Encoding]::UTF8.GetByteCount(($record | ConvertTo-Json -Compress -Depth 5))
    if ($script:ClaimBytes + $size -gt 3900000) { Set-ClaimsPartial; return }
    $script:ClaimBytes += $size + 1
    $script:ClaimIds[$Id] = $true
    $script:ClaimRecords.Add($record)
}
function Write-ClaimsReport {
    $report = [ordered]@{
        version = 1
        coverage = $script:ClaimsCoverage
        observed_at = (Get-Date).ToUniversalTime().ToString("yyyy-MM-dd'T'HH:mm:ss'Z'")
        claims = $script:ClaimRecords.ToArray()
    }
    $report | ConvertTo-Json -Compress -Depth 8
}
# END claims emitter

# Xcode runs only on macOS, so this adapter reports nothing on Windows.
$operation = if ($Arguments.Count) { $Arguments[0] } else { '' }
switch ($operation) {
    'programs' { '{"version":1,"programs":[]}'; exit 0 }
    'inventory' { Add-InventoryScope '/Applications' 'system' '/Applications' 'unsupported' 'unsupported'; Write-InventoryReport; exit 0 }
    'claims' { Set-ClaimsCoverage 'unsupported' 'unsupported'; Write-ClaimsReport; exit 0 }
    'validate' { [Console]::Error.WriteLine('xcode: Xcode runs only on macOS'); exit 1 }
    'doctor' { [Console]::Error.WriteLine('xcode: Xcode runs only on macOS'); exit 127 }
    'run' { [Console]::Error.WriteLine('xcode: Xcode runs only on macOS'); exit 127 }
    default { exit 2 }
}
