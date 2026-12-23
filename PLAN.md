# vgo plan

What is left to do. Finished work is not described here: see
[docs/PARITY.md](docs/PARITY.md) for the state of each component,
[docs/DECISIONS.md](docs/DECISIONS.md) for the decisions,
[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) for the design, and the git history
for the old plan with its dates and test runs.

## Quality gates

```bash
make check         # format, tidy, lint, extra linters, tests, vuln, sec, cross-compile
make race          # race tests, needs gcc
make race-docker   # race tests in a Linux container, for hosts without gcc
```

- A check that was not run is reported as not run.
- No placeholder that reports success, and no silently ignored option. What is not
  supported says so and exits non-zero.
- `PARITY.md` is kept up to date; ported files carry the IBM MIT header.
- Before writing a protocol or a file format, look for a trusted package that is
  still kept up, the standard library first (see
  [docs/DEPENDENCIES.md](docs/DEPENDENCIES.md)).

## Phases

The other documents name these numbers.

| Phase | Subject | State |
|---|---|---|
| 0 | Analysis and design | Done |
| 1 | CLI skeleton | Done |
| 2 | Configuration | Done |
| 3 | Core | Done |
| 4 | Boxes, downloads, progress bar | Done |
| 5 | VirtualBox and SSH | Done |
| 6 | Networks, folders, provisioning | Built; real runs left |
| 7 | Remaining lifecycle | Built; one hang not explained |
| 8 | Docker and Hyper-V | Built; Hyper-V not passed for real |
| 9 | Windows guests, triggers, push, other provisioners | Built; no real Windows guest, no WinSSH |
| 10 | Plugin SDK | Built; real runs left |
| 11 | libvirt and macOS | libvirt built in part; macOS provider not started |
| 12 | Hardening and release | Built; nothing released |
| 13 | Machine size and host check | Done; Hyper-V with a fake host only |
| 14 | Windows installer | Built; not signed |

## Next

Stopped on 2026-12-23, in this order:

1. [ ] Run the changed `TestVirtualBoxDisksAndCloudInit`. It failed once: on a busy
       computer Linux swapped the names `sda` and `sdb`, which the test relied on. The
       change is not committed and has not run; it is in
       `.claude/worktrees/agent-aeaa5e623754073e6`
2. [ ] Run on the code of all phases together: `TestVirtualBoxCloudInit`,
       `TestVirtualBoxProvisioners`, `TestGuestContainers`,
       `TestDocker(Chef|Puppet|PuppetServer|Salt|CFEngine)`,
       `make test-netfolders-docker`, `make integration-libvirt`. Fix what fails
3. [ ] A time limit for `VBoxManage startvm`, with a test, and debug logging that
       shows where time goes. On 2026-12-22 a machine restored by `snapshot pop`, with
       Hyper-V tests running beside it, never answered, and vgo waited 25 minutes
       instead of `boot_timeout`. The cause is not known
4. [ ] Tab completion of snapshot names (VirtualBox first)

Passed on that code on 2026-12-23: unit and race tests, all linters, the Linux and
macOS builds, the other VirtualBox, Docker and terminal tests, the release archives and
the installer files (built and inspected, not installed again).

## Not built

- [ ] libvirt: `package`, forwarded ports, public networks, extra disks, UEFI, arm64,
      NFS folders. On hold until there is a Linux host with KVM
- [ ] NFS on BSD and Solaris guests; `config.solaris`, `solaris11`, `smartos`
- [ ] WinSSH: listed as unsupported (ADR-042) until there is a Windows box
- [ ] macOS virtualisation provider: needs a Mac

## Never run for real

Can be tried on the development computer:

- [ ] Installing the NFS and SMB client in a machine that has none
- [ ] The new Linux guests: folder mounts, halt, reboot, DHCP; the networks of ALT and
      Photon. FreeBSD: an rsync folder and Ansible
- [ ] Guests tested with a fake only: OpenBSD, NetBSD, DragonFly, macOS, the four
      Solaris systems, Haiku, ESXi, Flatcar, NixOS, PLD, Mint, Trisquel
- [ ] `rsync` from Windows
- [ ] Plugin providers that take boxes, have snapshots, suspend, forwarded ports or
      rsync folders
- [ ] Chef, Puppet, Salt and CFEngine: installing on anything but Debian, a CFEngine
      client of another hub, proxies, `install_syndic`, `custom_config_path`
- [ ] Installer: double-clicking the file, an upgrade while vgo runs, a failed upgrade
      that rolls back, a user without a `Path`, SmartScreen with a downloaded file

Needs something else:

- [ ] Hyper-V. On 2026-12-21, as administrator, vgo imported, configured, booted and
      destroyed a real machine, but it got no IPv4 address from the Default Switch, so
      `up` stopped there and `TestHyperVLifecycle` failed. Windows' connection sharing
      service was stuck. Restart Windows and run
      `go test -tags integration -run TestHyperV ./test/integration` again
- [ ] A Windows SMB share: administrator rights
      (`go test ./internal/syncedfolder -run TestRealWindowsShare`)
- [ ] Windows guests (WinRM, NTLM, elevated, restart, folders, RDP): a Windows box
- [ ] libvirt with KVM, the default driver, on a normal Linux installation (systemd,
      polkit, AppArmor, SELinux); guests other than Alpine; versions older than 11.3
- [ ] NFS with a VirtualBox machine; NFS 4 mounted through vgo: a Linux computer
- [ ] NFS, SMB, rsync, completion and plugins on macOS: a Mac
- [ ] The program and the installer on an arm64 computer
- [ ] `push` to Heroku or a public server, and Chef's own packages: accounts, a licence
- [ ] Reaching a machine over its private network from this computer: Kaspersky's
      firewall forbids it. Between two machines it works

## Release

- [ ] The CI job `installer` (windows-latest) has not run yet
- [ ] The installer is not signed: no certificate
- [ ] WiX 5 is out of support; WiX 7 needs the owner to accept its agreement
- [ ] No release was published, so nothing was sent to winget

## Risks

| Risk | Effect | Response |
|---|---|---|
| Vagrant is at end of life | No upstream fixes to follow | Pin `7477627`; treat it as the specification |
| Public boxes disappear with the registry | No test or user boxes | Keep local copies; document building one |
| VirtualBox beside Hyper-V or WSL2 on Windows may run slowly or misbehave | Unreliable integration tests | Run them one at a time |
| Behaviour inferred from reading is wrong | Wrong port | Confirm "(from reading)" items against real Vagrant when it matters |
