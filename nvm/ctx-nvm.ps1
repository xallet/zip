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

# nvm-windows keeps one directory per Node.js version (v<version>) under
# NVM_HOME, each with node.exe, its global node_modules and their .cmd shims.
function Get-NvmRoot {
    $root = if ($env:NVM_HOME) { $env:NVM_HOME } elseif ($env:APPDATA) { Join-Path $env:APPDATA 'nvm' } else { '' }
    if ($root -and (Test-Path -LiteralPath $root -PathType Container)) { return $root }
    return $null
}
function Get-NodeVersions([string]$Root) {
    @(Get-ChildItem -LiteralPath $Root -Directory -Filter 'v*' -ErrorAction SilentlyContinue |
        Where-Object { Test-Path -LiteralPath (Join-Path $_.FullName 'node.exe') -PathType Leaf })
}

# The version of a global package, from its package.json.
function Get-PackageVersion([string]$Directory) {
    $file = Join-Path $Directory 'package.json'
    if (-not (Test-Path -LiteralPath $file -PathType Leaf)) { return $null }
    $text = Get-Content -LiteralPath $file -Raw -ErrorAction SilentlyContinue
    try { $version = ($text | ConvertFrom-Json).version; if ($version) { return [string]$version } } catch { }
    if ($text -match '"version"\s*:\s*"([^"]*)"') { return $Matches[1] }
    return ''
}

function Write-NvmInventory {
    $root = Get-NvmRoot
    if (-not $root) {
        Add-InventoryScope 'nvm' 'user' '' 'unsupported' 'tool_missing'
        return
    }
    if (-not (Test-InventoryReadable $root)) {
        Add-InventoryScope $root 'user' $root 'permission-denied' 'permission'
        return
    }
    Add-InventoryScope $root 'user' $root 'complete' ''
    foreach ($versionDir in Get-NodeVersions $root) {
        if (Test-InventoryLate) { Set-InventoryPartial $root; break }
        $version = $versionDir.Name.TrimStart('v')
        Add-InventoryInstallation $root "node/$version" 'runtime' 'node' $version '' $null @{} @((Join-Path $versionDir.FullName 'node.exe'))
        $modules = Join-Path $versionDir.FullName 'node_modules'
        if (-not (Test-Path -LiteralPath $modules -PathType Container)) { continue }
        if (-not (Test-InventoryReadable $modules)) { Add-InventoryScope $modules 'environment' $modules 'permission-denied' 'permission'; continue }
        Add-InventoryScope $modules 'environment' $modules 'complete' ''
        # A global package's commands are .cmd shims beside node.exe that call into it.
        $shims = @{}
        foreach ($shim in Get-ChildItem -LiteralPath $versionDir.FullName -File -Filter '*.cmd' -ErrorAction SilentlyContinue) {
            $text = Get-Content -LiteralPath $shim.FullName -Raw -ErrorAction SilentlyContinue
            if ($text -match 'node_modules\\(@[^\\]+\\[^\\]+|[^\\@][^\\]*)\\') {
                $name = $Matches[1] -replace '\\', '/'
                if (-not $shims.ContainsKey($name)) { $shims[$name] = New-Object System.Collections.Generic.List[string] }
                $shims[$name].Add($shim.FullName)
            }
        }
        $packages = @(Get-ChildItem -LiteralPath $modules -Directory -ErrorAction SilentlyContinue | Where-Object { $_.Name -notlike '.*' })
        foreach ($entry in $packages) {
            $directories = if ($entry.Name -like '@*') { @(Get-ChildItem -LiteralPath $entry.FullName -Directory -ErrorAction SilentlyContinue) } else { @($entry) }
            foreach ($directory in $directories) {
                $name = if ($entry.Name -like '@*') { "$($entry.Name)/$($directory.Name)" } else { $directory.Name }
                $packageVersion = Get-PackageVersion $directory.FullName
                if ($null -eq $packageVersion) { continue }
                $programs = if ($shims.ContainsKey($name)) { $shims[$name].ToArray() } else { @() }
                Add-InventoryInstallation $modules $name 'package' $name $packageVersion '' $null @{ node = $version } $programs
            }
        }
    }
}

$operation = if ($Arguments.Count) { $Arguments[0] } else { '' }
$payload = @($Arguments | Select-Object -Skip 1)
switch ($operation) {
    'programs' {
        $found = New-Object System.Collections.Generic.List[object]
        $root = Get-NvmRoot
        if ($root) {
            foreach ($versionDir in Get-NodeVersions $root) {
                $version = $versionDir.Name.TrimStart('v')
                foreach ($name in $payload) {
                    if ($name -notmatch '^[A-Za-z0-9._+-]+$') { continue }
                    foreach ($candidate in @("$name.exe", "$name.cmd")) {
                        $path = Join-Path $versionDir.FullName $candidate
                        if (Test-Path -LiteralPath $path -PathType Leaf) {
                            $found.Add([ordered]@{ name = $name; path = $path; version = $(if ($name -eq 'node') { $version } else { '' }); attributes = @{ node = $version } })
                        }
                    }
                }
            }
        }
        [ordered]@{ version = 1; programs = $found.ToArray() } | ConvertTo-Json -Compress -Depth 5
        exit 0
    }
    'inventory' { Write-NvmInventory; Write-InventoryReport; exit 0 }
    'validate' {
        $selection = if ($payload.Count) { $payload[0] } else { '' }
        if (($selection -and $selection -ne 'default') -or -not (Get-NvmRoot)) { [Console]::Error.WriteLine('nvm: nvm is not installed'); exit 1 }
        exit 0
    }
    'doctor' {
        $root = Get-NvmRoot
        if (-not $root) { [Console]::Error.WriteLine('nvm: nvm is not installed'); exit 127 }
        "nvm directory: $root"
        exit 0
    }
    'run' {
        if ($payload.Count -and $payload[0] -ne '--') { $payload = @($payload | Select-Object -Skip 1) }
        if ($payload.Count -and $payload[0] -eq '--') { $payload = @($payload | Select-Object -Skip 1) }
        $root = Get-NvmRoot
        $nvm = if ($root) { Join-Path $root 'nvm.exe' } else { '' }
        if (-not $nvm -or -not (Test-Path -LiteralPath $nvm -PathType Leaf)) { [Console]::Error.WriteLine('nvm: nvm is not installed'); exit 127 }
        & $nvm @payload
        exit $LASTEXITCODE
    }
    default { exit 2 }
}
