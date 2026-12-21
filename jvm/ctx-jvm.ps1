param([Parameter(ValueFromRemainingArguments = $true)][string[]]$Arguments)
$ErrorActionPreference = 'Stop'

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

# Selects one installed JDK or JRE by major version and runs java, javac or jar
# from it with JAVA_HOME set. User-level installs are searched before system
# ones so a developer's own choice wins for the same major version.
function Get-JavaHomes {
    $roots = @()
    if ($env:JAVA_HOME) { $roots += ,@($env:JAVA_HOME, 'java_home') }
    $userHome = [Environment]::GetFolderPath('UserProfile')
    $candidates = @(
        @((Join-Path $userHome '.jdks'), 'jdks'),
        @((Join-Path $userHome '.sdkman\candidates\java'), 'sdkman'),
        @((Join-Path $env:ProgramFiles 'Java'), 'system'),
        @((Join-Path $env:ProgramFiles 'Eclipse Adoptium'), 'system'),
        @((Join-Path $env:ProgramFiles 'Microsoft'), 'system'),
        @((Join-Path $env:ProgramFiles 'Amazon Corretto'), 'system'),
        @((Join-Path $env:ProgramFiles 'Zulu'), 'system')
    )
    foreach ($candidate in $candidates) {
        if (-not (Test-Path -LiteralPath $candidate[0] -PathType Container)) { continue }
        foreach ($entry in Get-ChildItem -LiteralPath $candidate[0] -Directory -ErrorAction SilentlyContinue) {
            $roots += ,@($entry.FullName, $candidate[1])
        }
    }
    $command = Get-Command java -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($command) { $roots += ,@((Split-Path -Parent (Split-Path -Parent $command.Source)), 'path') }
    $seen = @{}
    foreach ($root in $roots) {
        $path = $root[0]
        if (-not $path -or $seen.ContainsKey($path)) { continue }
        if (-not (Test-Path -LiteralPath (Join-Path $path 'bin\java.exe') -PathType Leaf)) { continue }
        $seen[$path] = $true
        [pscustomobject]@{ home = $path; source = $root[1] }
    }
}

function Get-JavaInventory {
    foreach ($entry in Get-JavaHomes) {
        $java = Join-Path $entry.home 'bin\java.exe'
        $output = (& $java -version 2>&1 | Out-String)
        if ($output -notmatch 'version "([^"]+)"') { continue }
        $version = $Matches[1]
        $major = if ($version.StartsWith('1.')) { $version.Split('.')[1] } else { ($version -split '[.+\-]')[0] }
        [pscustomobject]@{ selection = $major; home = $entry.home; version = $version; source = $entry.source }
    }
}

# The numeric version a claim carries for a JDK's JAVA_VERSION ("1.8.0_392" is
# 8.0.392, "17.0.13+11" is 17.0.13), or nothing for an early-access build.
function Get-ClaimJavaVersion([string]$Reported) {
    $version = ($Reported -split '\+')[0]
    if ($version.StartsWith('1.')) { $version = $version.Substring(2).Replace('_', '.') }
    if ($version -notmatch '^[0-9]+(\.[0-9]+)*$') { return $null }
    return (($version.Split('.') | ForEach-Object { $_ -replace '^0+(?=[0-9])', '' }) -join '.')
}

# An installation of any installer whose programs include a java with a javac
# beside it, in a JDK home with a release file, provides jdk at that JDK's
# version, bound through JAVA_HOME.
function Write-JavaClaims {
    foreach ($item in Read-ClaimInstallations) {
        $java = @($item.programs) | Where-Object { [string]$_ -match '[\\/]bin[\\/]java(\.exe)?$' } | Select-Object -First 1
        if (-not $java) { continue }
        try { $file = Get-Item -LiteralPath $java -Force -ErrorAction Stop } catch { continue }
        if ($file.LinkType -and $file.PSObject.Methods['ResolveLinkTarget']) {
            $target = $file.ResolveLinkTarget($true)
            if ($target) { $file = $target }
        }
        $suffix = if ($file.Name -like '*.exe') { '.exe' } else { '' }
        $jdkHome = Split-Path -Parent (Split-Path -Parent $file.FullName)
        $bin = Join-Path $jdkHome 'bin'
        $javac = Join-Path $bin "javac$suffix"
        $release = Join-Path $jdkHome 'release'
        if (-not (Test-Path -LiteralPath $javac -PathType Leaf) -or -not (Test-Path -LiteralPath $release -PathType Leaf)) { continue }
        $reported = ''
        foreach ($line in Get-Content -LiteralPath $release) {
            if ($line -match '^JAVA_VERSION="?([^"]*)"?') { $reported = $Matches[1]; break }
        }
        $number = Get-ClaimJavaVersion $reported
        if (-not $number) { continue }
        Add-Claim ([string]$item.vertex_id) ([string]$item.vertex_id) 'jdk' $number $reported @{ JAVA_HOME = $jdkHome } @($bin) ([ordered]@{ java = (Join-Path $bin "java$suffix"); javac = $javac }) @{ installer = [string]$item.installer }
    }
}

$operation = if ($Arguments.Count) { $Arguments[0] } else { '' }
$payload = @($Arguments | Select-Object -Skip 1)
if ($operation -eq 'claims') { Write-JavaClaims; Write-ClaimsReport; exit 0 }
$inventory = @(Get-JavaInventory)
# The first home wins when several installs share a major version.
$distinct = @($inventory | Group-Object selection | ForEach-Object { $_.Group[0] })
function Get-InstalledList { ($distinct | ForEach-Object { $_.selection }) -join ' ' }
function Find-Record($selection) { $distinct | Where-Object { $_.selection -eq $selection } | Select-Object -First 1 }

switch ($operation) {
    'list' { $distinct | ForEach-Object { $_.selection }; exit 0 }
    'observe' {
        $contexts = @($distinct | ForEach-Object {
            @{ selection = $_.selection; attributes = @{ kind = 'jvm'; isolation = 'host'; boundary = 'process'; version = $_.version; home = $_.home; source = $_.source } }
        })
        @{ version = 1; contexts = $contexts } | ConvertTo-Json -Compress -Depth 5
        exit 0
    }
    'validate' {
        $selection = if ($payload.Count) { $payload[0] } else { '' }
        if (-not $selection -or -not (Find-Record $selection)) { [Console]::Error.WriteLine("jvm: Java $selection is not installed (installed: $(Get-InstalledList))"); exit 1 }
        exit 0
    }
    'doctor' {
        $selection = if ($payload.Count) { $payload[0] } else { '' }
        $record = if ($selection) { Find-Record $selection } else { $distinct | Select-Object -First 1 }
        if ($selection -and -not $record) { [Console]::Error.WriteLine("jvm: Java $selection is not installed (installed: $(Get-InstalledList))"); exit 1 }
        if (-not $record) { [Console]::Error.WriteLine('jvm: no Java installation found'); exit 127 }
        & (Join-Path $record.home 'bin\java.exe') -version
        exit $LASTEXITCODE
    }
    'run' {
        $selection = ''
        if ($payload.Count -and $payload[0] -ne '--') { $selection = $payload[0]; $payload = @($payload | Select-Object -Skip 1) }
        if ($payload.Count -and $payload[0] -eq '--') { $payload = @($payload | Select-Object -Skip 1) }
        $record = if ($selection) { Find-Record $selection } else { $distinct | Select-Object -First 1 }
        if ($selection -and -not $record) { [Console]::Error.WriteLine("jvm: Java $selection is not installed (installed: $(Get-InstalledList))"); exit 1 }
        if (-not $record) { [Console]::Error.WriteLine('jvm: no Java installation found'); exit 127 }
        $tool = if ($env:EXT_ADAPTER_COMMAND -in @('javac', 'jar')) { $env:EXT_ADAPTER_COMMAND } else { 'java' }
        $executable = Join-Path $record.home "bin\$tool.exe"
        if (-not (Test-Path -LiteralPath $executable -PathType Leaf)) { [Console]::Error.WriteLine("jvm: $tool is not part of the selected installation"); exit 127 }
        $env:JAVA_HOME = $record.home
        $env:PATH = (Join-Path $record.home 'bin') + [IO.Path]::PathSeparator + $env:PATH
        & $executable @payload
        exit $LASTEXITCODE
    }
    default { exit 2 }
}
