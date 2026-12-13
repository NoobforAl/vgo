# Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
# SPDX-License-Identifier: MIT
#
# Every script starts with this. Its values arrive as JSON on standard input and
# are only ever data: nothing from a project or a box is part of a script.
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$WarningPreference = 'SilentlyContinue'
$ConfirmPreference = 'None'
# PowerShell 7 hands its module path down, and Windows PowerShell would load the
# wrong modules from it.
$env:PSModulePath = [Environment]::GetEnvironmentVariable('PSModulePath', 'Machine')

function Write-VgoLine([string] $Tag, $Value) {
    $json = ConvertTo-Json -InputObject $Value -Depth 5 -Compress
    # ASCII only, so that the code page of the console cannot change a name.
    $json = [regex]::Replace($json, '[^\x20-\x7e]', { param($m) '\u{0:x4}' -f [int][char]$m.Value })
    [Console]::Out.WriteLine($Tag + $json)
}

trap {
    Write-VgoLine 'vgo-error:' @{ message = [string]$_.Exception.Message }
    exit 1
}

$vgo = [Console]::In.ReadToEnd() | ConvertFrom-Json

# The machine with the ID, or nothing. Every machine is listed and compared, so
# that "not there" is never mistaken for a failure to ask.
function Get-VgoVM {
    @(Hyper-V\Get-VM | Where-Object { $_.Id.Guid -eq $vgo.vm }) | Select-Object -First 1
}

function Assert-VgoVM {
    $machine = Get-VgoVM
    if ($null -eq $machine) { throw "There is no Hyper-V machine with the ID $($vgo.vm)." }
    $machine
}
