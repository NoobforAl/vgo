# Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
# SPDX-License-Identifier: MIT
# Makes a machine from a box. A box is made by someone else, so nothing its
# machine says about this computer is kept: no path, device or port.
$disks = Join-Path $vgo.dataDir 'Virtual Hard Disks'
$null = [IO.Directory]::CreateDirectory($disks)

# Compare-VM describes the machine the box would become without making it.
$report = Hyper-V\Compare-VM -Path $vgo.config -Copy -GenerateNewId -VirtualMachinePath $vgo.dataDir `
    -SnapshotFilePath (Join-Path $vgo.dataDir 'Snapshots') -SmartPagingFilePath $vgo.dataDir `
    -VhdDestinationPath $disks
$vm = $report.VM
if ($null -eq $vm) {
    $why = @($report.Incompatibilities | ForEach-Object { $_.Message }) -join ' '
    throw "Hyper-V cannot read the machine of the box. $why"
}
if (@(Hyper-V\Get-VMAssignableDevice -VM $vm).Count) {
    throw 'The box asks for a device of this computer (discrete device assignment). vgo does not import it.'
}
if ((Get-Command Hyper-V\Get-VMPmemController -ErrorAction SilentlyContinue) -and
    @(Hyper-V\Get-VMPmemController -VM $vm).Count) {
    throw 'The box has a persistent memory controller. vgo does not import it.'
}

# Where the box says its disks are is never followed: only the file name counts,
# and it has to be a disk inside the box.
$attach = @()
$seen = @{}
foreach ($drive in @(Hyper-V\Get-VMHardDiskDrive -VM $vm)) {
    if ($null -ne $drive.DiskNumber -or -not $drive.Path) {
        throw 'The box attaches a physical disk of a computer. vgo does not import it.'
    }
    $name = [IO.Path]::GetFileName($drive.Path)
    if (@($vgo.disks) -notcontains $name) { throw "The machine of the box uses the disk '$name', which is not in the box." }
    if ($seen.ContainsKey($name)) { throw "The machine of the box uses the disk '$name' twice." }
    $seen[$name] = $true
    $attach += @{
        type = $drive.ControllerType; number = $drive.ControllerNumber; location = $drive.ControllerLocation; name = $name
    }
    Hyper-V\Remove-VMHardDiskDrive -VMHardDiskDrive $drive
}
if (-not $attach.Count) { throw 'The machine of the box has no hard disk.' }

$removed = @()
foreach ($drive in @(Hyper-V\Get-VMDvdDrive -VM $vm)) {
    if ($drive.Path) {
        Hyper-V\Set-VMDvdDrive -VMDvdDrive $drive -Path $null
        $removed += 'a DVD image'
    }
}
if ($vm.Generation -eq 1) {
    foreach ($drive in @(Hyper-V\Get-VMFloppyDiskDrive -VM $vm)) {
        if ($drive.Path) {
            Hyper-V\Set-VMFloppyDiskDrive -VMFloppyDiskDrive $drive -Path $null
            $removed += 'a floppy image'
        }
    }
}
foreach ($port in @(Hyper-V\Get-VMComPort -VM $vm)) {
    if ($port.Path) {
        Hyper-V\Set-VMComPort -VMComPort $port -Path $null
        $removed += 'a serial port pipe'
    }
}
Hyper-V\Get-VMNetworkAdapter -VM $vm | Hyper-V\Disconnect-VMNetworkAdapter
foreach ($adapter in @(Hyper-V\Get-VMFibreChannelHba -VM $vm)) {
    Hyper-V\Remove-VMFibreChannelHba -VMFibreChannelHba $adapter
    $removed += 'a Fibre Channel adapter'
}
if (Get-Command Hyper-V\Get-VMGpuPartitionAdapter -ErrorAction SilentlyContinue) {
    foreach ($adapter in @(Hyper-V\Get-VMGpuPartitionAdapter -VM $vm)) {
        Hyper-V\Remove-VMGpuPartitionAdapter -VMGpuPartitionAdapter $adapter
        $removed += 'a share of the graphics card'
    }
}
if (Get-Command Hyper-V\Get-VMRemoteFx3dVideoAdapter -ErrorAction SilentlyContinue) {
    foreach ($adapter in @(Hyper-V\Get-VMRemoteFx3dVideoAdapter -VM $vm -ErrorAction SilentlyContinue)) {
        Hyper-V\Remove-VMRemoteFx3dVideoAdapter -VMRemoteFx3dVideoAdapter $adapter
        $removed += 'a RemoteFX adapter'
    }
}
Hyper-V\Set-VM -VM $vm -AutomaticStartAction Nothing -AutomaticStopAction ShutDown
if ($vm.Generation -gt 1) {
    Hyper-V\Set-VMFirmware -VM $vm -EnableSecureBoot (Hyper-V\Get-VMFirmware -VM $vm).SecureBoot
}

foreach ($disk in $attach) {
    $source = Join-Path $vgo.boxDisks $disk.name
    # Get-VHD may read "[" as a wildcard, so it has to have looked at this very
    # file. A disk with a parent would reach any file of this computer.
    $info = @(Hyper-V\Get-VHD -Path $source)
    if ($info.Count -ne 1 -or [IO.Path]::GetFileName($info[0].Path) -ne $disk.name) {
        throw "The disk '$($disk.name)' of the box cannot be checked."
    }
    if ($info[0].ParentPath) {
        throw "The disk '$($disk.name)' of the box needs another disk. vgo imports only whole disks."
    }
    $target = Join-Path $disks $disk.name
    if ($vgo.linkedClone) {
        $null = Hyper-V\New-VHD -Path $target -ParentPath $source -Differencing
    } else {
        [IO.File]::Copy($source, $target, $false)
        [IO.File]::SetAttributes($target, [IO.FileAttributes]::Normal)
    }
}

$check = Hyper-V\Compare-VM -CompatibilityReport $report
$problems = @($check.Incompatibilities | ForEach-Object { $_.Message })
if ($problems.Count) { throw ('Hyper-V cannot import the machine of the box: ' + ($problems -join ' ')) }

$imported = Hyper-V\Import-VM -CompatibilityReport $report
try {
    # A checkpoint brings its own list of disks and devices, which nothing above
    # has looked at.
    if (@(Hyper-V\Get-VMSnapshot -VM $imported).Count) {
        throw 'The box carries checkpoints. vgo does not import it.'
    }
    if ([string]$imported.State -eq 'Saved') { Hyper-V\Remove-VMSavedState -VM $imported }
    foreach ($disk in $attach) {
        Hyper-V\Add-VMHardDiskDrive -VM $imported -ControllerType $disk.type -ControllerNumber $disk.number `
            -ControllerLocation $disk.location -Path (Join-Path $disks $disk.name)
    }
    if ($imported.Generation -gt 1) {
        $first = $attach | Sort-Object { $_.number }, { $_.location } | Select-Object -First 1
        $boot = Hyper-V\Get-VMHardDiskDrive -VM $imported -ControllerType $first.type `
            -ControllerNumber $first.number -ControllerLocation $first.location
        Hyper-V\Set-VMFirmware -VM $imported -FirstBootDevice $boot
    }
} catch {
    Hyper-V\Remove-VM -VM $imported -Force
    throw
}
Write-VgoLine 'vgo-result:' @{ id = [string]$imported.Id; removed = @($removed) }
