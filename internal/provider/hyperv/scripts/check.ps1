# Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
# SPDX-License-Identifier: MIT
$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($identity)
$service = Get-Service -Name vmms -ErrorAction SilentlyContinue
Write-VgoLine 'vgo-result:' @{
    module              = [bool](Get-Command Hyper-V\Get-VMSwitch -ErrorAction SilentlyContinue)
    service             = [string]$service.Status
    administrator       = $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
    # "Hyper-V Administrators"
    hypervAdministrator = [bool](@($identity.Groups | ForEach-Object { $_.Value }) -contains 'S-1-5-32-578')
}
