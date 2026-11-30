#Requires -Version 5.1
#Requires -RunAsAdministrator
[CmdletBinding()]
param([Parameter(Mandatory)][string]$ConfigPath)
$ErrorActionPreference = 'Stop'

$name = 'ShenxianAccessAgent'
$root = Join-Path $env:ProgramFiles 'Shenxian Access Agent'
$exe = Join-Path $root 'ShenxianAccessAgent.exe'
$config = Join-Path $root 'config.yml'
$source = Join-Path $PSScriptRoot 'ShenxianAccessAgent.exe'
$sc = Join-Path $env:SystemRoot 'System32\sc.exe'
$icacls = Join-Path $env:SystemRoot 'System32\icacls.exe'

function Invoke-Native {
    param([string]$Program, [string[]]$Arguments)
    & $Program @Arguments
    if ($LASTEXITCODE -ne 0) { throw "$Program failed with exit code $LASTEXITCODE" }
}

if ((Get-Service -Name $name -ErrorAction SilentlyContinue) -or
    (Test-Path -LiteralPath $root) -or [System.Diagnostics.EventLog]::SourceExists($name)) {
    throw 'Shenxian Access Agent is already installed or a previous installation still exists.'
}
if (!(Test-Path -LiteralPath $source -PathType Leaf)) {
    throw 'Extract the entire package before running Install.ps1.'
}
$sourceConfig = (Resolve-Path -LiteralPath $ConfigPath).ProviderPath
Invoke-Native $source @('-check-config', '-config', $sourceConfig)
$createdDirectory = $false
$createdService = $false
$createdEventSource = $false
try {
    New-Item -Path $root -ItemType Directory | Out-Null
    $createdDirectory = $true
    # Strip inherited Users access before copying the enrollment credential.
    Invoke-Native $icacls @($root, '/inheritance:r', '/grant:r',
        '*S-1-5-18:(OI)(CI)F', '*S-1-5-32-544:(OI)(CI)F')
    Copy-Item -LiteralPath $source -Destination $exe
    Copy-Item -LiteralPath $sourceConfig -Destination $config
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'Uninstall.ps1') -Destination $root

    $command = '"{0}" -config "{1}"' -f $exe, $config
    New-Service -Name $name -BinaryPathName $command -DisplayName 'Shenxian Access Agent' `
        -Description 'Authenticated Shenxian dashboard TCP forwarding and PowerShell terminal' `
        -StartupType Manual | Out-Null
    $createdService = $true
    Invoke-Native $sc @('config', $name, 'obj=', 'NT AUTHORITY\LocalService', 'start=', 'auto')
    Invoke-Native $sc @('sidtype', $name, 'unrestricted')
    $account = New-Object System.Security.Principal.NTAccount('NT SERVICE', $name)
    $sid = $account.Translate([System.Security.Principal.SecurityIdentifier]).Value
    Invoke-Native $icacls @($root, '/grant:r', "*${sid}:(OI)(CI)RX")
    New-EventLog -LogName Application -Source $name
    $createdEventSource = $true
    Invoke-Native $sc @('failure', $name, 'reset=', '86400', 'actions=', 'restart/5000/restart/15000/restart/60000')
    Start-Service -Name $name -ErrorAction Stop
    $service = Get-Service -Name $name
    try {
        $service.WaitForStatus([System.ServiceProcess.ServiceControllerStatus]::Running, [TimeSpan]::FromSeconds(20))
    } finally {
        $service.Dispose()
    }
    Write-Output 'Shenxian Access Agent is installed. Confirm the device appears online in the dashboard.'
} catch {
    if ($createdService) {
        Stop-Service -Name $name -ErrorAction SilentlyContinue
        & $sc delete $name
        if ($LASTEXITCODE -ne 0) {
            throw 'Installation failed and service deletion failed. Files were retained for recovery.'
        }
    }
    if ($createdEventSource) { Remove-EventLog -Source $name -ErrorAction SilentlyContinue }
    if ($createdDirectory) {
        for ($attempt = 0; $attempt -lt 10 -and (Test-Path -LiteralPath $root); $attempt++) {
            try { Remove-Item -LiteralPath $root -Recurse -Force }
            catch {
                if ($attempt -eq 9) { throw }
                Start-Sleep -Milliseconds 300
            }
        }
    }
    throw
}
