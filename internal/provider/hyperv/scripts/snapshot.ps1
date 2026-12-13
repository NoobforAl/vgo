# Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
# SPDX-License-Identifier: MIT
$vm = Assert-VgoVM

# -Name of the snapshot cmdlets reads "*" and "?" as wildcards, so the names are
# compared here and the cmdlets are given the snapshot itself.
function Find-VgoSnapshot {
    $found = @(Hyper-V\Get-VMSnapshot -VM $vm | Where-Object { $_.Name -ceq $vgo.name })
    if ($found.Count -eq 0) { throw "The machine has no checkpoint named '$($vgo.name)'." }
    if ($found.Count -gt 1) {
        throw "The machine has several checkpoints named '$($vgo.name)'. Rename them in Hyper-V Manager."
    }
    $found[0]
}

$names = @()
switch ($vgo.action) {
    'list' {
        $names = @(Hyper-V\Get-VMSnapshot -VM $vm | Sort-Object CreationTime | ForEach-Object { [string]$_.Name })
    }
    'save' {
        $type = [string]$vm.CheckpointType
        if ($type -eq 'Disabled') { Hyper-V\Set-VM -VM $vm -CheckpointType Standard }
        try {
            Hyper-V\Checkpoint-VM -VM $vm -SnapshotName $vgo.name
        } finally {
            if ($type -eq 'Disabled') { Hyper-V\Set-VM -VM $vm -CheckpointType Disabled }
        }
    }
    'restore' { Hyper-V\Restore-VMSnapshot -VMSnapshot (Find-VgoSnapshot) -Confirm:$false }
    'delete' { Hyper-V\Remove-VMSnapshot -VMSnapshot (Find-VgoSnapshot) -Confirm:$false }
    default { throw 'Unknown action.' }
}
Write-VgoLine 'vgo-result:' @{ names = $names }
