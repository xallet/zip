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

# The interpreters the inventory asks about: those on PATH and those the
# common installers keep off it. The Microsoft Store stubs in WindowsApps open
# the Store when run, and CTX's own directory holds shims, so both are left out.
function Get-InventoryInterpreters {
    $hostDirs = @(foreach ($hostExecutable in @($env:EXT_HOST_EXECUTABLE, $env:EXT_EXECUTABLE)) { if ($hostExecutable) { Split-Path -Parent $hostExecutable } })
    $paths = New-Object System.Collections.Generic.List[string]
    foreach ($dir in ($env:PATH -split ';')) {
        if (-not $dir -or $dir -like '*\WindowsApps*' -or $dir -like '*\shims*' -or $hostDirs -contains $dir.TrimEnd('\')) { continue }
        foreach ($name in @('python.exe', 'python3.exe')) { $paths.Add((Join-Path $dir $name)) }
    }
    foreach ($pattern in @(
            $(if ($env:LOCALAPPDATA) { Join-Path $env:LOCALAPPDATA 'Programs\Python\Python*\python.exe' }),
            $(if ($env:ProgramFiles) { Join-Path $env:ProgramFiles 'Python*\python.exe' }),
            $(if ($env:USERPROFILE) { Join-Path $env:USERPROFILE '.pyenv\pyenv-win\versions\*\python.exe' }),
            $(if ($env:APPDATA) { Join-Path $env:APPDATA 'uv\python\*\python.exe' }),
            $(if ($env:USERPROFILE) { Join-Path $env:USERPROFILE 'miniconda3\python.exe' }),
            $(if ($env:USERPROFILE) { Join-Path $env:USERPROFILE 'anaconda3\python.exe' }),
            $(if ($env:USERPROFILE) { Join-Path $env:USERPROFILE 'miniforge3\python.exe' }))) {
        if ($pattern) { Get-ChildItem -Path $pattern -File -ErrorAction SilentlyContinue | ForEach-Object { $paths.Add($_.FullName) } }
    }
    $seen = @{}
    foreach ($path in $paths) {
        if (-not (Test-Path -LiteralPath $path -PathType Leaf) -or $seen.ContainsKey($path.ToLowerInvariant())) { continue }
        $seen[$path.ToLowerInvariant()] = $true
        $path
    }
}

# The virtual environments the inventory knows of: the active one, and those
# virtualenvwrapper, pipx, uv, Poetry and conda keep in their own directories.
function Get-InventoryEnvironments {
    $patterns = @($env:VIRTUAL_ENV, $env:CONDA_PREFIX)
    if ($env:WORKON_HOME) { $patterns += Join-Path $env:WORKON_HOME '*' }
    if ($env:USERPROFILE) {
        $patterns += @((Join-Path $env:USERPROFILE 'Envs\*'), (Join-Path $env:USERPROFILE '.virtualenvs\*'),
            (Join-Path $env:USERPROFILE '.local\pipx\venvs\*'), (Join-Path $env:USERPROFILE 'miniconda3\envs\*'),
            (Join-Path $env:USERPROFILE 'anaconda3\envs\*'), (Join-Path $env:USERPROFILE 'miniforge3\envs\*'),
            (Join-Path $env:USERPROFILE '.conda\envs\*'))
    }
    if ($env:PIPX_HOME) { $patterns += Join-Path $env:PIPX_HOME 'venvs\*' }
    if ($env:LOCALAPPDATA) { $patterns += @((Join-Path $env:LOCALAPPDATA 'pipx\pipx\venvs\*'), (Join-Path $env:LOCALAPPDATA 'pypoetry\Cache\virtualenvs\*')) }
    if ($env:APPDATA) { $patterns += Join-Path $env:APPDATA 'uv\tools\*' }
    foreach ($pattern in $patterns) {
        if (-not $pattern) { continue }
        Get-Item -Path $pattern -ErrorAction SilentlyContinue | Where-Object { $_.PSIsContainer -and (Test-Path -LiteralPath (Join-Path $_.FullName 'Lib\site-packages') -PathType Container) } | ForEach-Object { $_.FullName }
    }
}

# Add-SiteDistributions lists the distributions of one site directory in a scope.
function Add-SiteDistributions([string]$Scope, [string]$Site) {
    if (-not (Test-InventoryReadable $Site)) { Set-InventoryPartial $Scope; return }
    foreach ($dist in Get-ChildItem -LiteralPath $Site -Directory -ErrorAction SilentlyContinue | Where-Object { $_.Name -like '*.dist-info' -or $_.Name -like '*.egg-info' }) {
        $egg = $dist.Name -like '*.egg-info'
        $name = ''; $version = ''
        $metadata = Join-Path $dist.FullName $(if ($egg) { 'PKG-INFO' } else { 'METADATA' })
        if (Test-Path -LiteralPath $metadata -PathType Leaf) {
            foreach ($line in Get-Content -LiteralPath $metadata -TotalCount 64 -ErrorAction SilentlyContinue) {
                if (-not $line) { break }
                if (-not $name -and $line -like 'Name: *') { $name = $line.Substring(6) }
                elseif (-not $version -and $line -like 'Version: *') { $version = $line.Substring(9) }
            }
        }
        if (-not $name) {
            $base = $dist.Name -replace '\.(dist|egg)-info$', '' -replace '-py[0-9.]+$', ''
            $dash = $base.IndexOf('-')
            if ($dash -lt 1) { continue }
            $name = $base.Substring(0, $dash); $version = $base.Substring($dash + 1)
        }
        $id = ($name.ToLowerInvariant() -replace '[-_.]+', '-')
        $requested = if ($egg) { $null } else { Test-Path -LiteralPath (Join-Path $dist.FullName 'REQUESTED') -PathType Leaf }
        $attributes = @{}
        $installer = Join-Path $dist.FullName 'INSTALLER'
        if (Test-Path -LiteralPath $installer -PathType Leaf) { $attributes.installer = [string](Get-Content -LiteralPath $installer -TotalCount 1) }
        # RECORD paths are relative to the site directory; an egg's
        # installed-files.txt to the egg-info directory.
        $record = Join-Path $dist.FullName $(if ($egg) { 'installed-files.txt' } else { 'RECORD' })
        $base = if ($egg) { $dist.FullName } else { $Site }
        $programs = @(foreach ($line in Get-Content -LiteralPath $record -ErrorAction SilentlyContinue) {
            $entry = ($line -split ',')[0].Trim('"')
            if ($entry -match '^\.\.[\\/]' -and $entry -match '[\\/](Scripts|bin)[\\/][^\\/]+$') { [System.IO.Path]::GetFullPath([System.IO.Path]::Combine($base, $entry)) }
        })
        Add-InventoryInstallation $Scope $id 'distribution' $name $version '' $requested $attributes $programs
    }
}

# Each interpreter's site directory, each user site directory and each known
# virtual environment is a scope. Interpreters run only to say where their
# site directories are (isolated, without site); pip never runs.
function Write-PythonInventory {
    $sites = @{}
    $found = $false
    $code = 'import sys, sysconfig, site; p = sysconfig.get_paths(); print(sys.prefix != getattr(sys, "base_prefix", sys.prefix)); print(p["purelib"]); print(p["platlib"]); print(site.getusersitepackages() if hasattr(site, "getusersitepackages") else "")'
    foreach ($python in Get-InventoryInterpreters) {
        if (Test-InventoryLate) { break }
        # Windows PowerShell turns a native command's stderr into an error under Stop.
        try { $lines = @(& $python -I -S -c $code 2>$null) } catch { continue }
        if ($LASTEXITCODE -ne 0 -or $lines.Count -lt 3) { continue }
        $found = $true
        if ($lines[0] -ne 'False') { continue }
        foreach ($index in 1..3) {
            $site = if ($index -lt $lines.Count) { [string]$lines[$index] } else { '' }
            if (-not $site -or -not (Test-Path -LiteralPath $site -PathType Container)) { continue }
            $site = (Resolve-Path -LiteralPath $site).ProviderPath.TrimEnd('\')
            if ($sites.ContainsKey($site.ToLowerInvariant())) { continue }
            $sites[$site.ToLowerInvariant()] = $true
            $kind = if ($index -eq 3) { 'user' } elseif ($env:USERPROFILE -and $site.StartsWith($env:USERPROFILE, [System.StringComparison]::OrdinalIgnoreCase)) { 'user' } else { 'system' }
            if (-not (Test-InventoryReadable $site)) { Add-InventoryScope $site $kind $site 'permission-denied' 'permission'; continue }
            Add-InventoryScope $site $kind $site 'complete' ''
            Add-SiteDistributions $site $site
        }
    }
    foreach ($venv in Get-InventoryEnvironments) {
        if (Test-InventoryLate) { break }
        $venv = $venv.TrimEnd('\')
        if ($sites.ContainsKey($venv.ToLowerInvariant())) { continue }
        $sites[$venv.ToLowerInvariant()] = $true
        $found = $true
        $site = Join-Path $venv 'Lib\site-packages'
        if (-not (Test-InventoryReadable $site)) { Add-InventoryScope $venv 'environment' $venv 'permission-denied' 'permission'; continue }
        Add-InventoryScope $venv 'environment' $venv 'complete' ''
        Add-SiteDistributions $venv $site
    }
    if (-not $found) { Add-InventoryScope 'python' 'system' '' 'unsupported' 'tool_missing' }
}


function Get-RealPython {
    if ($env:EXT_ADAPTER_REAL_COMMAND -and (Test-Path -LiteralPath $env:EXT_ADAPTER_REAL_COMMAND -PathType Leaf)) {
        return $env:EXT_ADAPTER_REAL_COMMAND
    }
    foreach ($name in @('python3', 'python')) {
        if ($env:EXT_EXECUTABLE -and (Test-Path -LiteralPath $env:EXT_EXECUTABLE -PathType Leaf)) {
            $prefixArgs = if ($env:EXT_PRODUCT_PREFIX) { @($env:EXT_PRODUCT_PREFIX) } else { @() }
            $resolved = & $env:EXT_EXECUTABLE @prefixArgs real $name 2>$null
            if ($LASTEXITCODE -eq 0 -and $resolved -and (Test-Path -LiteralPath $resolved -PathType Leaf)) { return $resolved }
        }
        $command = Get-Command $name -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
        if ($command) { return $command.Source }
    }
    return $null
}

# CTX passes every copy it found in EXT_PROGRAMS, one tab-separated line each:
# name, path, realpath, version, installers, on_path. Outside CTX only the copy
# on PATH is known.
function Get-PythonCandidates {
    if ($null -ne $env:EXT_PROGRAMS) {
        $rows = foreach ($line in ($env:EXT_PROGRAMS -split "`n")) {
            $f = $line.TrimEnd("`r") -split "`t"
            if ($f.Count -ge 6 -and @('python3', 'python') -contains $f[0] -and $f[1]) {
                [pscustomobject]@{ rank = $(if ($f[5] -eq '1') { 0 } else { 1 }); executable = $f[1]; manager = $(if ($f[4]) { $f[4] } else { 'path' }) }
            }
        }
        return @($rows | Sort-Object rank)
    }
    $executable = Get-RealPython
    if ($executable) { return @([pscustomobject]@{ rank = 0; executable = $executable; manager = 'path' }) }
    return @()
}

function Get-PythonStates {
    $seen = @{}
    foreach ($candidate in Get-PythonCandidates) {
        if (-not (Test-Path -LiteralPath $candidate.executable -PathType Leaf)) { continue }
        $versionArguments = @('-c', 'import platform; print(platform.python_version())')
        $version = (& $candidate.executable @versionArguments 2>$null | Out-String).Trim()
        if ($LASTEXITCODE -ne 0 -or -not $version) { continue }
        $parts = $version.Split('.'); $selection = "$($parts[0]).$($parts[1])"
        if ($seen.ContainsKey($selection)) { continue }
        $seen[$selection] = $true
        [pscustomobject]@{ selection = $selection; executable = $candidate.executable; version = $version; manager = $candidate.manager }
    }
}

function Find-PythonState($selection) {
    Get-PythonStates | Where-Object { $_.selection -eq $selection } | Select-Object -First 1
}

$operation = if ($Arguments.Count) { $Arguments[0] } else { '' }
$payload = @($Arguments | Select-Object -Skip 1)
switch ($operation) {
    'action' {
        $python = Get-RealPython
        if (-not $python) { throw 'Python interpreter missing' }
        & $python -I -S (Join-Path $PSScriptRoot 'action.py') @payload
        exit $LASTEXITCODE
    }
    'inventory' { Write-PythonInventory; Write-InventoryReport; exit 0 }
    'list' {
        Get-PythonStates | ForEach-Object { $_.selection }
        exit 0
    }
    'observe' {
        $contexts = @(Get-PythonStates | ForEach-Object { @{ selection = $_.selection; attributes = @{ kind = 'python'; version = $_.version; isolation = 'host'; manager = $_.manager; executable = $_.executable } } })
        @{ version = 1; contexts = $contexts } | ConvertTo-Json -Compress -Depth 5
        exit 0
    }
    'validate' {
        $selection = if ($payload.Count) { $payload[0] } else { '' }
        if (-not $selection -or -not (Find-PythonState $selection)) { [Console]::Error.WriteLine("python: Python $selection is not installed"); exit 1 }
        exit 0
    }
    'doctor' {
        $selection = if ($payload.Count) { $payload[0] } else { '' }
        $state = if ($selection) { Find-PythonState $selection } else { $null }
        if ($selection -and -not $state) { [Console]::Error.WriteLine("python: Python $selection is not installed"); exit 1 }
        $executable = if ($state) { $state.executable } else { Get-RealPython }
        if (-not $executable) { [Console]::Error.WriteLine('python: Python is not installed'); exit 127 }
        & $executable --version
        exit $LASTEXITCODE
    }
    'run' {
        $selection = ''
        if ($payload.Count -and $payload[0] -ne '--') { $selection = $payload[0]; $payload = @($payload | Select-Object -Skip 1) }
        if ($payload.Count -and $payload[0] -eq '--') { $payload = @($payload | Select-Object -Skip 1) }
        $state = if ($selection) { Find-PythonState $selection } else { $null }
        if ($selection -and -not $state) { [Console]::Error.WriteLine("python: Python $selection is not installed"); exit 1 }
        $executable = if ($state) { $state.executable } else { Get-RealPython }
        if (-not $executable) { [Console]::Error.WriteLine('python: Python is not installed'); exit 127 }
        & $executable @payload
        exit $LASTEXITCODE
    }
    default { exit 2 }
}
