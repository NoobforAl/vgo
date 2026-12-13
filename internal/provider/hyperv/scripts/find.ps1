# Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
# SPDX-License-Identifier: MIT
# The machines whose configuration lies in the data directory of a machine of
# vgo, which is where an import that was cut short leaves one.
$prefix = $vgo.dataDir.TrimEnd('\') + '\'
$ids = @(Hyper-V\Get-VM | Where-Object {
        ([string]$_.ConfigurationLocation + '\').StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase)
    } | ForEach-Object { [string]$_.Id })
Write-VgoLine 'vgo-result:' @{ ids = $ids }
