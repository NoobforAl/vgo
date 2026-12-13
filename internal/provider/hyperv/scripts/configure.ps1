# Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
# SPDX-License-Identifier: MIT
# Sets up a machine that is off.
$vm = Assert-VgoVM
$setVM = (Get-Command Hyper-V\Set-VM).Parameters

if ($vgo.name -and $vm.Name -cne $vgo.name) { Hyper-V\Set-VM -VM $vm -NewVMName $vgo.name }
if ($vgo.processors) { Hyper-V\Set-VM -VM $vm -ProcessorCount $vgo.processors }

if ($vgo.memory -or $vgo.maxMemory) {
    $now = Hyper-V\Get-VMMemory -VM $vm
    if ($vgo.memory) {
        $startup = $minimum = $maximum = [long]$vgo.memory * 1MB
    } else {
        $startup = $now.Startup
        $minimum = $now.Minimum
        $maximum = $now.Maximum
    }
    if ($vgo.maxMemory) {
        $maximum = [long]$vgo.maxMemory * 1MB
        if ($maximum -lt $minimum -or $maximum -lt $startup) {
            throw 'hyperv.maxmemory is less than the memory the machine starts with.'
        }
        Hyper-V\Set-VM -VM $vm -DynamicMemory
        Hyper-V\Set-VM -VM $vm -MemoryMinimumBytes $minimum -MemoryMaximumBytes $maximum -MemoryStartupBytes $startup
    } else {
        Hyper-V\Set-VM -VM $vm -StaticMemory
        Hyper-V\Set-VM -VM $vm -MemoryStartupBytes $startup
    }
}

Hyper-V\Set-VM -VM $vm -AutomaticStartAction $vgo.autoStartAction -AutomaticStopAction $vgo.autoStopAction

if ((Get-Command Hyper-V\Set-VMProcessor).Parameters.ContainsKey('ExposeVirtualizationExtensions')) {
    Hyper-V\Set-VMProcessor -VM $vm -ExposeVirtualizationExtensions ([bool]$vgo.virtualizationExtensions)
} elseif ($vgo.virtualizationExtensions) {
    throw 'This version of Hyper-V cannot set hyperv.enable_virtualization_extensions.'
}

if ($setVM.ContainsKey('CheckpointType')) {
    $type = 'Disabled'
    if ($vgo.checkpoints) { $type = 'Standard' }
    Hyper-V\Set-VM -VM $vm -CheckpointType $type
} elseif ($vgo.checkpoints) {
    throw 'This version of Hyper-V cannot set the checkpoint type. Set hyperv.enable_checkpoints to false.'
}
if ($setVM.ContainsKey('AutomaticCheckpointsEnabled')) {
    Hyper-V\Set-VM -VM $vm -AutomaticCheckpointsEnabled ([bool]$vgo.automaticCheckpoints)
} elseif ($vgo.automaticCheckpoints) {
    throw 'This version of Hyper-V has no automatic checkpoints.'
}

$adapters = @(Hyper-V\Get-VMNetworkAdapter -VM $vm)
if (-not $adapters.Count) { throw 'The machine has no network adapter, so it cannot be reached.' }
if ($vgo.switch) {
    $chosen = @(Hyper-V\Get-VMSwitch | Where-Object { $_.Id.Guid -eq $vgo.switch })
    if ($chosen.Count -ne 1) { throw "There is no virtual switch with the ID $($vgo.switch)." }
    foreach ($adapter in $adapters) {
        Hyper-V\Connect-VMNetworkAdapter -VMNetworkAdapter $adapter -VMSwitch $chosen[0]
    }
}
if ($vgo.vlan) { Hyper-V\Set-VMNetworkAdapterVlan -VMNetworkAdapter $adapters[0] -Access -VlanId $vgo.vlan }
if ($vgo.mac) { Hyper-V\Set-VMNetworkAdapter -VMNetworkAdapter $adapters[0] -StaticMacAddress $vgo.mac }

foreach ($wanted in @($vgo.services)) {
    if ($null -eq $wanted) { continue }
    $service = @(Hyper-V\Get-VMIntegrationService -VM $vm | Where-Object {
            if ($wanted.id) {
                ([string]$_.Id).EndsWith($wanted.id, [StringComparison]::OrdinalIgnoreCase)
            } else {
                $_.Name -eq $wanted.name
            }
        })
    if (-not $service.Count) { throw "The machine has no integration service '$($wanted.name)'." }
    if ($wanted.enable) {
        Hyper-V\Enable-VMIntegrationService -VMIntegrationService $service
    } else {
        Hyper-V\Disable-VMIntegrationService -VMIntegrationService $service
    }
}

if ($setVM.ContainsKey('EnhancedSessionTransportType')) {
    $transport = 'VMBus'
    if ($vgo.enhancedSession) { $transport = 'HvSocket' }
    Hyper-V\Set-VM -VM $vm -EnhancedSessionTransportType $transport
} elseif ($vgo.enhancedSession) {
    throw 'This version of Hyper-V cannot set hyperv.enable_enhanced_session_mode.'
}

Write-VgoLine 'vgo-result:' @{}
