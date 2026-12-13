# Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
# SPDX-License-Identifier: MIT
# The state of a machine and, when asked, the addresses it may be reached at.
$vm = Get-VgoVM
if ($null -eq $vm) {
    Write-VgoLine 'vgo-result:' @{ state = 'not_created'; addresses = @() }
    exit 0
}
$addresses = @()
if ($vgo.addresses -and [string]$vm.State -eq 'Running') {
    $adapters = @(Hyper-V\Get-VMNetworkAdapter -VM $vm)
    foreach ($adapter in $adapters) { $addresses += @($adapter.IPAddresses) }
    # Without an address from the integration services, the neighbors of this
    # computer may know one by the MAC address of the machine.
    if (-not @($addresses | Where-Object { $_ -like '*.*' -and $_ -notlike '169.254.*' }).Count) {
        foreach ($adapter in $adapters) {
            $mac = $adapter.MacAddress -replace '(.{2})(?!$)', '$1-'
            if ($mac -and $mac -ne '00-00-00-00-00-00') {
                $addresses += @(Get-NetNeighbor -LinkLayerAddress $mac -ErrorAction SilentlyContinue |
                        Where-Object { [string]$_.State -ne 'Unreachable' } |
                        ForEach-Object { $_.IPAddress })
            }
        }
    }
}
Write-VgoLine 'vgo-result:' @{
    state     = [string]$vm.State
    addresses = @($addresses | ForEach-Object { [string]$_ })
}
