# Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
# SPDX-License-Identifier: MIT
$vm = Assert-VgoVM
switch ($vgo.action) {
    'start' { Hyper-V\Start-VM -VM $vm }
    'turn_off' { Hyper-V\Stop-VM -VM $vm -TurnOff -Force }
    'resume' { Hyper-V\Resume-VM -VM $vm }
    'save' { Hyper-V\Save-VM -VM $vm }
    'discard_saved' { Hyper-V\Remove-VMSavedState -VM $vm }
    'delete' {
        if ((Get-Command Hyper-V\Set-VM).Parameters.ContainsKey('AutomaticCheckpointsEnabled')) {
            Hyper-V\Set-VM -VM $vm -AutomaticCheckpointsEnabled $false -ErrorAction SilentlyContinue
        }
        Hyper-V\Remove-VM -VM $vm -Force
    }
    default { throw 'Unknown action.' }
}
Write-VgoLine 'vgo-result:' @{}
