# Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
# SPDX-License-Identifier: MIT
$switches = @(Hyper-V\Get-VMSwitch | ForEach-Object {
        @{ id = [string]$_.Id; name = [string]$_.Name; type = [string]$_.SwitchType }
    })
Write-VgoLine 'vgo-result:' @{ switches = $switches }
