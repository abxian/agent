#Requires -Version 5.1
#Requires -RunAsAdministrator
[CmdletBinding()]
param()
$ErrorActionPreference = 'Stop'

$name = 'ShenxianAccessAgent'
$root = Join-Path $env:ProgramFiles 'Shenxian Access Agent'
$exe = Join-Path $root 'ShenxianAccessAgent.exe'
$config = Join-Path $root 'config.yml'
$expected = '"{0}" -config "{1}"' -f $exe, $config
$sc = Join-Path $env:SystemRoot 'System32\sc.exe'

$directory = Get-Item -LiteralPath $root -ErrorAction SilentlyContinue
if ($directory -and ($directory.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
    throw 'The installation directory is a reparse point. Resolve it before removing the service.'
}
$serviceInfo = Get-CimInstance -ClassName Win32_Service -Filter "Name='$name'"
if (!$serviceInfo) {
    if ($directory) { throw 'The service is missing. Inspect the remaining installation directory before removing it.' }
    Write-Output 'Shenxian Access Agent is already uninstalled.'
    return
}
if ($serviceInfo.PathName -ne $expected) {
    throw 'The service executable does not match the expected installation path.'
}
$service = Get-Service -Name $name
try {
    if ($service.Status -ne 'Stopped') {
        if ($service.Status -ne 'StopPending') { $service.Stop() }
        $service.WaitForStatus([System.ServiceProcess.ServiceControllerStatus]::Stopped, [TimeSpan]::FromSeconds(30))
    }
} finally {
    $service.Dispose()
}
& $sc delete $name
if ($LASTEXITCODE -ne 0) { throw "Could not remove the service (exit code $LASTEXITCODE)." }
if ([System.Diagnostics.EventLog]::SourceExists($name)) { Remove-EventLog -Source $name }
for ($attempt = 0; $attempt -lt 10 -and (Test-Path -LiteralPath $root); $attempt++) {
    try { Remove-Item -LiteralPath $root -Recurse -Force }
    catch {
        if ($attempt -eq 9) { throw }
        Start-Sleep -Milliseconds 300
    }
}
Write-Output 'Shenxian Access Agent was uninstalled.'
