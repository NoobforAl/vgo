# Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
# SPDX-License-Identifier: MIT
# How big the disks of a box can grow, which is what a machine may come to need.
$total = [long]0
foreach ($name in @($vgo.disks)) {
    $info = @(Hyper-V\Get-VHD -Path (Join-Path $vgo.boxDisks $name))
    if ($info.Count -ne 1) { throw "The disk '$name' of the box cannot be read." }
    $total += [Math]::Max([long]$info[0].Size, [long]$info[0].FileSize)
}
Write-VgoLine 'vgo-result:' @{ bytes = $total }
