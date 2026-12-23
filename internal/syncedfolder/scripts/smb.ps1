# Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
# SPDX-License-Identifier: MIT
#
# What vgo does with the SMB shares of Windows. The values arrive on standard
# input as the base64 of JSON, and the answer leaves the same way, so that no
# code page can change a name. Nothing of a project is part of this text, and no
# password is ever on a command line.
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$WarningPreference = 'SilentlyContinue'
$ConfirmPreference = 'None'
# PowerShell 7 hands its module path down, and Windows PowerShell would load the
# wrong modules from it.
$env:PSModulePath = [Environment]::GetEnvironmentVariable('PSModulePath', 'Machine')

function Write-VgoAnswer([string] $Tag, $Value) {
    $json = ConvertTo-Json -InputObject $Value -Depth 5 -Compress
    [Console]::Out.WriteLine($Tag + [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($json)))
}

trap {
    Write-VgoAnswer 'vgo-error:' @{ message = [string]$_.Exception.Message }
    exit 1
}

$vgo = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String([Console]::In.ReadToEnd().Trim())) | ConvertFrom-Json

# Every share is listed and compared: a name given to Get-SmbShare may hold
# wildcards.
function Get-VgoShare([string] $Name) {
    @(SmbShare\Get-SmbShare | Where-Object { $_.Name -eq $Name }) | Select-Object -First 1
}

# Remove-VgoShare removes a share that has the mark of the machine, and no other.
function Remove-VgoShare([string] $Name) {
    $share = Get-VgoShare $Name
    if ($null -ne $share -and $share.Description -ceq $vgo.mark) {
        $share | SmbShare\Remove-SmbShare -Force
    }
}

# The names of the accounts depend on the language of Windows, so an account is
# looked up by the ways people write it.
function Resolve-VgoAccount([string] $User) {
    $names = @($User)
    if ($User -match '^([^@\\]+)@([^@\\]+)$') {
        $names += $Matches[2] + '\' + $Matches[1]
        $names += 'MicrosoftAccount\' + $User
    }
    foreach ($name in $names) {
        try {
            $sid = ([Security.Principal.NTAccount]$name).Translate([Security.Principal.SecurityIdentifier])
            return $sid.Translate([Security.Principal.NTAccount]).Value
        } catch [Security.Principal.IdentityNotMappedException] {
            continue
        }
    }
    throw "Windows knows no account named '$User'."
}

switch ($vgo.action) {
    'list' {
        $shares = @(SmbShare\Get-SmbShare | ForEach-Object {
            @{ name = [string]$_.Name; path = [string]$_.Path; description = [string]$_.Description }
        })
        Write-VgoAnswer 'vgo-result:' @{ shares = $shares }
    }
    'account' {
        Write-VgoAnswer 'vgo-result:' @{ account = Resolve-VgoAccount $vgo.user }
    }
    'validate' {
        Add-Type -AssemblyName System.DirectoryServices.AccountManagement
        $valid = $false
        foreach ($kind in 'Machine', 'Domain') {
            try {
                $context = New-Object System.DirectoryServices.AccountManagement.PrincipalContext($kind)
                if ($context.ValidateCredentials($vgo.user, $vgo.password)) { $valid = $true; break }
            } catch {
                continue
            }
        }
        Write-VgoAnswer 'vgo-result:' @{ valid = $valid }
    }
    'change' {
        # Accounts first: with a wrong one nothing is changed.
        $create = @($vgo.create | Where-Object { $null -ne $_ })
        $accounts = @{}
        foreach ($share in $create) { $accounts[$share.name] = Resolve-VgoAccount $share.user }
        foreach ($name in @($vgo.remove | Where-Object { $null -ne $_ })) { Remove-VgoShare $name }
        foreach ($share in $create) {
            # One that is there already is made again, for its path and account.
            Remove-VgoShare $share.name
            SmbShare\New-SmbShare -Name $share.name -Path $share.path -Description $vgo.mark `
                -FullAccess $accounts[$share.name] | Out-Null
        }
        Write-VgoAnswer 'vgo-result:' @{}
    }
    default { throw "Unknown action '$($vgo.action)'." }
}
