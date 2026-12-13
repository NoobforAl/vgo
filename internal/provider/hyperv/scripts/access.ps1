# Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
# SPDX-License-Identifier: MIT
# Hyper-V runs machines as SYSTEM, which has to be able to use their files.
$system = @((Get-Acl -LiteralPath $vgo.path).Access | Where-Object {
        $sid = ''
        try { $sid = $_.IdentityReference.Translate([Security.Principal.SecurityIdentifier]).Value } catch { }
        $full = [Security.AccessControl.FileSystemRights]::FullControl
        $sid -eq 'S-1-5-18' -and $_.AccessControlType -eq 'Allow' -and ($_.FileSystemRights -band $full) -eq $full
    })
Write-VgoLine 'vgo-result:' @{ access = ($system.Count -gt 0) }
