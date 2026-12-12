# Repository areas outside `lib/` and `plugins/`

Source: the reference checkout, revision `747762783149cb6fe3bd6480970b5b1e660be5e5`
(version 2.4.10.dev, a shallow clone with one commit, so history is unknown).
Paths are relative to that checkout. Facts were read from the source; anything
not verified says "unknown". Decisions are proposals: **port** (copy or
translate into vgo), **replace** (native Go or new material), **exclude**.

## 1. Licence findings

The root `LICENSE` is MIT (Copyright IBM Corp. 2026) and `vagrant.gemspec` says
`MIT`. Most source files carry `SPDX-License-Identifier: MIT`. Exceptions and
points to note:

| Path | Finding | Action |
|---|---|---|
| `templates/license/license.tmpl`, `license.html.tmpl`, `license.rtf.tmpl` | **Business Source License** text, "Licensed Work: Vagrant 2.4.3 or later" (licence text copyright MariaDB; change licence MPL 2.0) | Do not port or bundle |
| `.ci/release-initiator`, `.ci/generate-licenses` | The release script **overwrites `LICENSE` with the BUSL template** (release commit and the next development commit); the other script builds installer licence files from the same templates | Take source only from the pinned MIT revision. Never take release tags, artifacts or later commits without re-checking `LICENSE` |
| `.ci/.ci-utility-files/common.sh` | SPDX **MPL-2.0** | Exclude |
| `.ci/load-ci.sh` | SPDX **MPL-2.0** | Exclude |
| `contrib/bash/completion.sh` | MIT, but third-party copyright (2014 Kura), no SPDX | Exclude (vgo generates completion). If ported, keep the notice |
| `test/unit/plugins/guests/photon/cap/configure_networks_test.rb`, `docker_test.rb` | "Copyright (c) 2015 VMware, Inc. All Rights Reserved.", no SPDX or licence grant in the file | Do not copy; write vgo's own tests |
| `test/unit/plugins/synced_folders/rsync/helper_test.rb` | Fixture quotes `rsync --version` output, including its copyright line | Do not copy the fixture text |
| `lib/vagrant/util/which.rb`, `plugins/commands/cloud/util.rb` | SPDX MIT, but comments say adapted from / modified from Stack Overflow posts. The repository states no licence for those posts (the site's own terms are CC BY-SA) | Do not translate; `exec.LookPath` replaces the first, and the second belongs to the excluded cloud command |
| `lib/vagrant/util/hash_with_indifferent_access.rb`, `numeric.rb` | Comments say taken from Thor/Rails and borrowed from ActiveSupport; no upstream notice | Not needed in Go |
| `docs/img/` (`vagrant-trusted-by-logos.png`, `logo-hashicorp.svg`, `logo-text.svg`, `vmware.svg`, `systems/*.svg`, `favicons/`, `og-image.png`) | Brand marks, including third-party company logos. The MIT licence does not grant trademark rights | Exclude |

No vendored source tree (no `vendor/` directory) and no git submodules were
found (`.gitmodules` is empty). Ruby gem dependencies are not in the repository.
The search covered licence files, SPDX headers, copyright lines, common licence
names and attribution comments; it cannot prove that no unmarked copied code
exists. `.copywrite.hcl` declares the project licence as MIT.

## 2. `keys/`

Public, deliberately insecure keypairs for base boxes (`keys/README.md`).

| File | Content |
|---|---|
| `vagrant.key.rsa` | RSA private key (PEM, "RSA PRIVATE KEY"; 2048-bit by public key length) |
| `vagrant` | Byte-identical to `vagrant.key.rsa` (legacy single-key path) |
| `vagrant.pub.rsa` | RSA public key |
| `vagrant.key.ed25519` | ED25519 private key (OpenSSH format) |
| `vagrant.pub.ed25519` | ED25519 public key |
| `vagrant.pub` | Both public keys, one per line |
| `README.md` | Says Vagrant before 2.3.8 uses only the RSA key, so boxes should include both |

**Types that exist: RSA and ED25519 only.** (vgo may *generate* ECDSA keys at
insertion time; no insecure ECDSA key is shipped.)

- Use: `lib/vagrant/environment.rb` copies `vagrant` to
  `~/.vagrant.d/insecure_private_key` and `vagrant.key.*` to
  `insecure_private_keys/` (mode 0600 off Windows). The SSH communicator
  compares configured keys with `vagrant.key.*` and removes `vagrant.pub` from
  the guest after inserting a new key.
- vgo: **port** all six key files unchanged (`go:embed`). No per-file licence
  header; they fall under the repository `LICENSE`. Attribute through
  `NOTICE` and `LICENSE.vagrant`.
- Trap: do not regenerate or reformat them. Existing boxes trust these exact
  keys, and detection compares file content.

## 3. `templates/`

68 files: 56 ERB, 8 locale YAML, 3 licence templates, `rgloader.rb`. Rendered by
`lib/vagrant/util/template_renderer.rb` (Erubi, `trim: true`).

**Can Go `text/template` replace ERB? Yes, for all of them.** The templates use
interpolation, `if`/`else`, `each` loops and a few expressions
(`options.fetch(:nm_controlled, "no")`, `map`/`join`, and a
`gateway = nil` / `||=` accumulation in `gentoo/network_systemd`). These need
small template functions (`join`, `default`) or precomputed fields. They must be
rewritten; ERB cannot be reused. Trim behaviour differs (`{{-`/`-}}` must be
placed by hand), and missing map keys print `<no value>` in Go, so use typed
structs and golden tests (`test/unit/templates/` is a useful reference).

| Path | Used by | Decision |
|---|---|---|
| `guests/alpine/network_{dhcp,static}.erb` | guest alpine | port (phase 6) |
| `guests/alt/network_{dhcp,static,ipv4address,ipv4route}.erb` | guest alt | port |
| `guests/arch/default_network/*`, `guests/arch/systemd_networkd/*` (dhcp, static, static6) | guest arch | port |
| `guests/coreos/etcd.service.erb` | **no reference found** outside the changelog | exclude |
| `guests/debian/network_{dhcp,static,static6}.erb` | guest debian and descendants (ubuntu, kali, mint, elementary, trisquel); amazon when it uses systemd-networkd | port |
| `guests/freebsd/*` | guest freebsd, dragonflybsd | port |
| `guests/funtoo/*` | guest funtoo | port |
| `guests/gentoo/network_{dhcp,static,static6,systemd}.erb` | guest gentoo | port |
| `guests/linux/etc_fstab.erb` | linux `persist_mount_shared_folder` | port |
| `guests/netbsd/*`, `guests/openbsd/*` | guests netbsd, openbsd | port |
| `guests/nixos/{hostname,network}.erb` | guest nixos | port |
| `guests/redhat/*` | guest redhat and descendants; amazon otherwise | port |
| `guests/slackware/*`, `guests/suse/*` | guests slackware, suse | port |
| `networking/network_manager/network_manager_device.erb` | `lib/vagrant/util/guest_networks.rb` (NetworkManager path, redhat) | port |
| `nfs/exports_{linux,darwin,bsd}.erb` | hosts linux; darwin; bsd and freebsd | port (linux 6, others 11) |
| `package_Vagrantfile.erb` | providers virtualbox and hyperv `package` | replace: it emits Ruby; depends on vgo's box/config format |
| `commands/init/Vagrantfile.erb`, `Vagrantfile.min.erb` | `vagrant init` | replace if vgo's config format is not Ruby, else port |
| `commands/ssh_config/config.erb` | `vagrant ssh-config` | port (output is parsed by other tools) |
| `commands/winrm_config/config.erb` | `vagrant winrm-config` | port (phase 9) |
| `config/messages.erb`, `config/validation_failed.erb` | config error reporting (core, plugin install) | replace with Go formatting |
| `provisioners/chef_client/client.erb`, `chef_solo/solo.erb`, `chef_zero/zero.erb` | chef provisioner | port (phase 9) |
| `license/*` | `.ci` release scripts only | exclude (BUSL, section 1) |
| `rgloader.rb` | copied by `environment.rb` to load installer-encoded Ruby | exclude (Ruby only) |

Guest network templates write Ruby-independent config files, so porting them
keeps guest behaviour identical.

## 4. `templates/locales/`

| File | Loaded by |
|---|---|
| `en.yml` (about 3200 lines) | core (`lib/vagrant.rb`) |
| `command_ps.yml` | `commands/powershell` |
| `command_rdp.yml` | `commands/rdp` |
| `comm_winrm.yml` | `communicators/winrm`, `commands/powershell` |
| `guest_windows.yml` | `guests/windows` |
| `providers_docker.yml` | `providers/docker` |
| `providers_hyperv.yml` | `providers/hyperv` |
| `synced_folder_smb.yml` | `synced_folders/smb` |

Other locale files live inside plugins: `plugins/commands/cloud/locales/en.yml`,
`plugins/commands/port/locales/en.yml`, and `plugins/pushes/{atlas,ftp,heroku,local-exec}/locales/en.yml`.

Decision: **port the messages** used by vgo features; English only exists. They
are Ruby I18n strings with `%{name}` placeholders (not ERB and not Go template
syntax), so vgo needs a converter or a tiny formatter. Text that mentions Ruby,
plugins (gems) or Vagrant Cloud must be rewritten.

## 5. `contrib/`

| Path | Purpose | Decision |
|---|---|---|
| `bash/completion.sh` | Bash completion (third-party MIT) | replace (generated by the CLI library) |
| `zsh/_vagrant`, `zsh/generate_zsh_completion.rb` | Zsh completion and its generator | replace |
| `sudoers/{linux-fedora,linux-suse,linux-ubuntu,osx}` | Passwordless sudo rules for NFS export commands | port later with NFS; rules must match the exact commands vgo runs |
| `vim/`, `emacs/`, `st/` | Editor syntax for Ruby Vagrantfiles | exclude |
| `README.md` | Index | exclude |

## 6. `docs/content/`

200 files of website documentation (MDX): `docs/` (CLI, providers,
provisioning, networking, synced folders, Vagrantfile and so on), `intro/`,
`vagrant-cloud/`, `vmware/`. Related: `docs/data/` (site navigation),
`docs/img/`, `docs/redirects.jsonc`.

Decision: **exclude** from vgo; use as a behaviour reference. Reasons: it is a
website source for another product name and includes hosted-service and VMware
material. vgo writes its own documentation.

## 7. `test/`

| Path | Purpose | Decision |
|---|---|---|
| `test/unit/` (488 `_test.rb` files) | RSpec tests for core, plugins and templates, with dummy provider and communicator under `support/` | replace with Go tests; use as the behaviour specification |
| `test/unit/templates/` | Expected template rendering | reference for golden tests |
| `test/acceptance/` | vagrant-spec tests for virtualbox and docker, with skeleton Vagrantfiles | replace |
| `test/vagrant-spec/` | Nested-virtualisation runner (VMware host), configs, scripts | exclude |
| `test/config/acceptance_boxes.yml`, `test/support/isolated_environment.rb` | Test support | exclude |

## 8. `ext/`, `tasks/`, `.ci/`, `bin/`, `scripts/`

| Area | Purpose | Native Go replaces it? | Decision |
|---|---|---|---|
| `ext/vagrant/vagrant_ssl/` | C extension that loads the OpenSSL "legacy" and "default" providers into Ruby | Yes: Go has its own crypto. Unknown whether any box or key vgo must accept needs a legacy algorithm | exclude |
| `tasks/*.rake` | Rake tasks: test, acceptance, gem bundling | `go test`, release tooling | exclude |
| `.ci/` | HashiCorp build, nightly, release, sync and Packet spec-test scripts; partly MPL-2.0 | vgo needs its own CI | exclude |
| `bin/vagrant` | Ruby entry point: early flag handling (`--debug`, `--timestamp`, `--no-color`, `--color`, `--local` plugin behaviour), signal trapping, plugin init, then `Vagrant::CLI` | `cmd/` main | replace; **port the behaviour** of global flags, environment variables and exit handling |
| `scripts/sign.sh`, `setup_tests`, `install_rvm` | Release signing and Ruby test environment setup | Yes | exclude |

## 9. Top-level files and `.github/`

| File | Purpose | Decision |
|---|---|---|
| `LICENSE` | MIT | port (already done: `LICENSE.vagrant` at the vgo root matches it, ignoring line endings) |
| `README.md` | Project introduction | replace |
| `CHANGELOG.md` | Release history | exclude; useful for finding the reason for a behaviour |
| `RELEASE.md` | Release process | exclude |
| `version.txt` | `2.4.10.dev` | replace (vgo versioning); note that `Vagrant.require_version` in user configs compares against a version |
| `vagrant.gemspec`, `Gemfile`, `Rakefile` | Ruby packaging; the gemspec lists the runtime libraries | replace with `go.mod` |
| `Vagrantfile` | Development VM for working on Vagrant | exclude |
| `vagrant-spec.config.example.rb` | Acceptance test configuration example | exclude |
| `.copywrite.hcl`, `.gitignore`, `.gitmodules`, `.vimrc`, `.yardopts` | Repository tooling | exclude |
| `.github/` | CI workflows, issue templates, contribution rules | exclude |
