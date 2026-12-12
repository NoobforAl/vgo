# Environment variable inventory

Source: every match of `\bVAGRANT_[A-Z0-9_]+` in `lib`, `plugins`, `bin`, `ext`, `templates` of the
read-only reference checkout `vagrant/`. Paths are relative to it. "unknown" means not established
from the source.

"Set" means presence alone counts: in Ruby an empty string is truthy, so Go code must use
`os.LookupEnv`, not compare with `""`. "Non-empty" is stated where the code requires it.

vgo column: **Yes** honour; **No** not applicable; **Later (n)** honour from phase n.

## VAGRANT_* variables

| Name | Purpose | Accepted values | Default | Read in | vgo |
|---|---|---|---|---|---|
| VAGRANT_ALIAS_FILE | Aliases file | path | `<home>/aliases` | `lib/vagrant/environment.rb` | Yes (1) |
| VAGRANT_ALLOW_PLUGIN_SOURCE_ERRORS | Ignore unreachable gem sources | set | off | `lib/vagrant/bundler.rb` | No (RubyGems) |
| VAGRANT_ALLOW_PRERELEASE | Allow prerelease plugin dependencies | set | off | `lib/vagrant/shared_helpers.rb` | No (RubyGems) |
| VAGRANT_APPIMAGE | Running as AppImage | set | off | `lib/vagrant/util/subprocess.rb` | No |
| VAGRANT_APPIMAGE_HOST_LD_LIBRARY_PATH | `LD_LIBRARY_PATH` for external binaries in AppImage | path list | none | `lib/vagrant/util/subprocess.rb` | No |
| VAGRANT_ARG_SEP | false match: placeholder string used to split the ansible-galaxy command | | | `plugins/provisioners/ansible/provisioner/host.rb` | No |
| VAGRANT_ARG_SEPARATOR | false match: Ruby constant holding the above | | | same file | No |
| VAGRANT_BOX_UPDATE_CHECK_DISABLE | Default `config.vm.box_check_update` to false | non-empty | check enabled | `plugins/kernel_v2/config/vm.rb` | Later (4) |
| VAGRANT_CHECKPOINT_DISABLE | Disable version/alert check | set | enabled | `lib/vagrant/util/checkpoint_client.rb` | No (vgo has no check; accept silently) |
| VAGRANT_CLOUD_LOG | Written (not read) by Vagrant to pass the log level to the `vagrant_cloud` gem | log level | copy of log level | `plugins/commands/cloud/plugin.rb` | No |
| VAGRANT_CLOUD_TOKEN | Cloud access token; beats the stored `data/vagrant_login_token`; `ATLAS_TOKEN` is the last fallback | token | none | `plugins/commands/cloud/client/client.rb` | No (cloud excluded). Open: private catalogs that need a token |
| VAGRANT_COLON | false match: constant, `:` in box directory names is `-VAGRANTCOLON-` | | | `lib/vagrant/box_collection.rb` | No variable; the on-disk token matters (4) |
| VAGRANT_COMMA | false match: machine-readable escape `%!(VAGRANT_COMMA)` | | | `lib/vagrant/ui.rb` | No variable; reproduce the escape (1) |
| VAGRANT_CWD | Directory to start the Vagrantfile search from | existing directory, else error | process cwd | `lib/vagrant/environment.rb` | Yes (1) |
| VAGRANT_DEFAULT_PROVIDER | Force the default provider | provider name, non-empty | auto-detect | `lib/vagrant/environment.rb` | Yes (5) |
| VAGRANT_DEFAULT_TEMPLATE | `init` template (`--template` wins) | path, `.erb` optional | built-in | `plugins/commands/init/command.rb` | Yes (5) |
| VAGRANT_DETECTED_OS | OS hint from the launcher | contains `cygwin` or `msys` | unset | `lib/vagrant/util/platform.rb` | No |
| VAGRANT_DISABLE_PLUGIN_INIT | Skip plugin initialisation; set internally for `plugin` commands | set | off | `lib/vagrant/shared_helpers.rb`, `plugins/commands/plugin/action/repair_plugins.rb`; set in `bin/vagrant` | No |
| VAGRANT_DISABLE_RESOLV_REPLACE | Veto the Ruby DNS resolver replacement | set | off | `lib/vagrant/shared_helpers.rb` | No |
| VAGRANT_DISABLE_SMBMFSYMLINKS | Do not add `mfsymlinks` to SMB mounts | set | option added | `plugins/synced_folders/smb/cap/mount_options.rb` | Later (6) |
| VAGRANT_DISABLE_STRICT_DEPENDENCY_ENFORCEMENT | Relax plugin dependency resolution | set | strict | `lib/vagrant/shared_helpers.rb` | No |
| VAGRANT_DISABLE_VBOXSYMLINKCREATE | Do not enable symlink creation in VirtualBox shared folders (per-folder `SharedFoldersEnableSymlinksCreate` still wins) | set | symlinks enabled | `plugins/providers/virtualbox/synced_folder.rb` | Later (6) |
| VAGRANT_DOTFILE_PATH | Local state directory; relative paths resolve against the project root; ignored for child environments | path, non-empty | `.vagrant` (vgo: `.vgo`) | `lib/vagrant/environment.rb` | Yes (1), with the refusal rule below |
| VAGRANT_ENABLE_RESOLV_REPLACE | Use the Ruby DNS resolver replacement | set | off | `lib/vagrant/shared_helpers.rb` | No |
| VAGRANT_EXPERIMENTAL | Experimental features | comma list, lower-cased; `1` = all; first item `0` = none. Only flag found in code: `none_communicator` | none | `lib/vagrant/util/experimental.rb` | No (decide per feature) |
| VAGRANT_FORCE_COLOR | Force coloured output | set | auto | `bin/vagrant` | Yes (1) |
| VAGRANT_HOME | Global state directory | path | Windows `%USERPROFILE%/.vagrant.d`, else `~/.vagrant.d` (vgo: `~/.vgo.d`) | `lib/vagrant/shared_helpers.rb`; read/set for WSL in `lib/vagrant/util/platform.rb` | Yes (1), with the refusal rule below |
| VAGRANT_HOST_ARCHITECTURE | Override detected host architecture | string, non-empty | detected | `lib/vagrant/util/platform.rb` | Yes (4) |
| VAGRANT_I_KNOW_WHAT_IM_DOING_PLEASE_BE_QUIET | Suppress certain warnings | set | off | `lib/vagrant/shared_helpers.rb` | No |
| VAGRANT_IGNORE_WINRM_PLUGIN | Silence the obsolete `vagrant-winrm` plugin warning | set | off | `plugins/communicators/winrm/plugin.rb` | No |
| VAGRANT_INSTALL_LOCAL_PLUGINS | Install Vagrantfile-declared plugins without asking | set | prompt | `lib/vagrant/shared_helpers.rb` | Later (10) |
| VAGRANT_INSTALLER_EMBEDDED_DIR | Embedded directory of the official installer (only used when INSTALLER_ENV is set) | path | none | `lib/vagrant/shared_helpers.rb`, `templates/rgloader.rb` | No |
| VAGRANT_INSTALLER_ENV | Marks an official installer run | set | unset | `lib/vagrant/shared_helpers.rb` | No |
| VAGRANT_IS_HYPERV_ADMIN | Skip the Hyper-V administrator check | set | check | `lib/vagrant/util/platform.rb` | Later (8) |
| VAGRANT_LOCAL_PLUGINS_LOAD | Read the project Vagrantfile for `plugin` commands without `--local` | set | off | `bin/vagrant` | Later (10) |
| VAGRANT_LOG | Log level, logs go to stderr | trace, debug, info, warn, error, fatal (any case); unknown values fall back to fatal | logging off | `lib/vagrant.rb`, `lib/vagrant/shared_helpers.rb`; set by `--debug` | Yes (1) |
| VAGRANT_LOG_FILE | Send logs to a file instead | path, non-empty | stderr | `lib/vagrant.rb` | Yes (1) |
| VAGRANT_LOG_TIMESTAMP | Timestamp log lines (`YYYY-MM-DD HH:MM:SS`) | set | off | `lib/vagrant.rb`; set by `--timestamp` | Yes (1) |
| VAGRANT_MAX_REBOOT_RETRY_DURATION | Seconds to wait for a guest reboot | integer; below 1 means default | 120 | `plugins/guests/linux/cap/reboot.rb`, `plugins/guests/windows/cap/reboot.rb` | Later (6) |
| VAGRANT_NO_COLOR | Disable colour | set | auto | `bin/vagrant` | Yes (1) |
| VAGRANT_NO_PARALLEL | Disable parallel actions | set | parallel where supported | `lib/vagrant/environment.rb` | Yes (5) |
| VAGRANT_NO_PLUGINS | Disable plugins | set | enabled | `lib/vagrant/shared_helpers.rb`; set in `bin/vagrant` | Later (10) |
| VAGRANT_OLD | false match: prefix test that keeps `VAGRANT_OLD*` out of the log | | | `lib/vagrant.rb` | No |
| VAGRANT_OLD_ENV | false match: prefix of installer-saved variables | | | `lib/vagrant.rb` (`original_env`) | No |
| VAGRANT_OLD_ENV_ | false match: the same prefix, stripped to recover the original name | any `VAGRANT_OLD_ENV_<NAME>` | | `lib/vagrant.rb` | No |
| VAGRANT_OLD_ENV_PATH | `PATH` as it was before the installer changed it | path list | `PATH` | `lib/vagrant/util/which.rb`, `lib/vagrant/util/platform.rb` | No |
| VAGRANT_POWERSHELL_VERSION_DETECTION_TIMEOUT | Seconds allowed for PowerShell version detection | integer; below 1 means default | 30 | `lib/vagrant/util/powershell.rb` | Later (8) |
| VAGRANT_PREFER_SYSTEM_BIN | Prefer the system `ssh` found on the original PATH | `0` disables; anything else enables | enabled | `lib/vagrant/util/ssh.rb` | Later (5): only relevant if vgo ships or chooses between ssh binaries |
| VAGRANT_PREFERRED_POWERSHELL | PowerShell executable | `pwsh` or `powershell` (`.exe` stripped); others ignored | `pwsh` first | `lib/vagrant/util/powershell.rb` | Later (8) |
| VAGRANT_PREFERRED_PROVIDERS | Preferred providers for default selection | comma list | empty | `lib/vagrant/environment.rb` | Yes (5) |
| VAGRANT_SERVER_ACCESS_TOKEN_BY_URL | Append the access token to box URLs as a query parameter | set | off | `plugins/commands/cloud/auth/middleware/add_authentication.rb`, `add_downloader_authentication.rb` | No (cloud excluded; also exposes tokens in URLs) |
| VAGRANT_SERVER_URL | Box catalog server; beats `config.vm.box_server_url` | URL, non-empty | `https://vagrantcloud.com` | `lib/vagrant/shared_helpers.rb` | Yes (4) |
| VAGRANT_SKIP_SUBPROCESS_JAILBREAK | Do not restore the pre-Ruby environment for child processes | set | restore | `lib/vagrant/util/subprocess.rb` | No |
| VAGRANT_SLASH | false match: constant, `/` in box directory names is `-VAGRANTSLASH-` | | | `lib/vagrant/box_collection.rb` | No variable; the on-disk token matters (4) |
| VAGRANT_UPGRADE_SILENT_1_5 | Skip the 1.1 to 1.5 home upgrade prompt | set | prompt | `lib/vagrant/environment.rb` | No |
| VAGRANT_USE_VAGRANT_TRIGGERS | Silence the obsolete `vagrant-triggers` plugin warning | set | off | `plugins/kernel_v2/plugin.rb` | No |
| VAGRANT_USER_AGENT_PROVISIONAL_STRING | Suffix for the download User-Agent | string | empty | `lib/vagrant/util/downloader.rb` | Later (4), optional |
| VAGRANT_VAGRANTFILE | Vagrantfile name (not a path) | file name | `Vagrantfile`, then `vagrantfile` | `lib/vagrant/environment.rb` | Yes (1) |
| VAGRANT_WSL_ACCESS_WINDOWS_USER | false match: appears only in an error message; the code reads `..._WSL_WINDOWS_ACCESS_USER` | | | `templates/locales/en.yml` | No |
| VAGRANT_WSL_DISABLE_VAGRANT_HOME | Do not override `VAGRANT_HOME` under WSL | set | override | `lib/vagrant/util/platform.rb` | No (no WSL support planned in the phase list) |
| VAGRANT_WSL_ENABLE_WINDOWS_ACCESS | Let WSL Vagrant manage Windows-side machines | set | off | `lib/vagrant/util/platform.rb` | No, same reason |
| VAGRANT_WSL_WINDOWS_ACCESS_USER | Windows user for that access | user name | detected | `lib/vagrant/util/platform.rb` | No, same reason |
| VAGRANT_WSL_WINDOWS_ACCESS_USER_HOME_PATH | Windows user home as seen from WSL | path | from `wslpath` | `lib/vagrant/util/platform.rb` | No, same reason |

## Documented but not found in the searched directories

`docs/content/docs/other/environmental-variables.mdx` also lists these. They have no match in the
searched directories; they presumably belong to the launcher or installer (not verified).

| Name | Documented purpose | vgo |
|---|---|---|
| VAGRANT_DEBUG_LAUNCHER | Debug the launcher binary | No |
| VAGRANT_DETECTED_ARCH | Architecture hint from the launcher | No |
| VAGRANT_DISABLE_WINCURL | Use the mingw curl instead of Windows curl | No |
| VAGRANT_SUPPRESS_GO_EXPERIMENTAL_WARNING | Silence the vagrant-go warning | No |
| VAGRANT_WINPTY_DISABLE | Do not wrap interactive processes in winpty | No |

## Other variables that change behaviour

| Name | Effect | Where | vgo |
|---|---|---|---|
| HTTP_PROXY, HTTPS_PROXY, FTP_PROXY, NO_PROXY (and lower case) | No read found in Vagrant's Ruby code. Box downloads run `curl`, which inherits the environment and applies its own proxy rules | (child process) | Yes (4): Go's `http.ProxyFromEnvironment`; check no-proxy and lower-case differences against curl |
| SSH_AUTH_SOCK | No host-side read found; the ssh client and SSH library use it for agent auth (library behaviour not verified). `plugins/communicators/ssh/communicator.rb` handles the **guest** value when forwarding the agent | | Yes (5), including Windows agent handling |
| EDITOR, VISUAL | Not read | | No |
| CURL_CA_BUNDLE | Passed to curl; set explicitly only inside the installer | `lib/vagrant/util/downloader.rb` | Yes (4), as a CA override |
| SSL_CERT_FILE | Documented as passed through; no read found | docs | Yes (4); Go honours it on some Unix systems only |
| ATLAS_TOKEN | Token fallback for cloud and the atlas push | cloud client, `plugins/pushes/atlas/config.rb` | No |
| USERPROFILE | Default home location on Windows | `lib/vagrant/shared_helpers.rb` | Yes |
| PATH, PATHEXT | Locating external tools | `lib/vagrant/util/which.rb` | Yes |
| VBOX_INSTALL_PATH, VBOX_MSI_INSTALL_PATH | Locate `VBoxManage` on Windows | `plugins/providers/virtualbox/driver/base.rb` | Yes (5) |
| SYSTEMDRIVE, PROGRAMFILES | Fallback `VBoxManage` locations | same | Yes (5) |
| TERM, ANSICON, OSTYPE | Colour support and Cygwin/MSYS detection on Windows | `lib/vagrant/util/platform.rb` | Yes (1) for colour detection |
| names listed in `config.ssh.forward_env` | Copied into the ssh child process | `lib/vagrant/util/ssh.rb` | Yes (5) |
| POSIXLY_CORRECT | Cleared before option parsing, so it has no effect | `lib/vagrant/plugin/v2/command.rb` | Ignore |
| nodosfilewarning | Set for ssh on Cygwin | `lib/vagrant/util/ssh.rb` | No |
| DYLD_LIBRARY_PATH | Adjusted for installer binaries on macOS | `lib/vagrant/util/subprocess.rb` | No |
| BUNDLE_GEMFILE, BUNDLE_ORIG_MANPATH, MANPATH, RUBYOPT, GEM_HOME, GEM_PATH, CFLAGS, CPPFLAGS, LDFLAGS | Ruby, Bundler and gem-build plumbing | `lib/`, `ext/`, `plugins/commands/plugin/gem_helper.rb` | No |

Variables read by third-party gems (for example the Checkpoint library) are unknown.

## Protecting real Vagrant state

vgo defaults to `~/.vgo.d` and `.vgo/`, but honours `VAGRANT_HOME` and `VAGRANT_DOTFILE_PATH`, which
may point at real Vagrant state. It must refuse to write there.

### On-disk layout written by real Vagrant

Home directory (`Environment#setup_home_path` and related). Note that loading any environment
writes to it, even for read-only commands.

| Entry | Notes |
|---|---|
| `setup_version` | Text file, `1.5` (older `1.1`). Written on first use if absent |
| `rgloader/loader.rb` | Ruby shim copied from `templates/rgloader.rb` |
| `insecure_private_key`, `insecure_private_keys/` | Copied keys |
| `boxes/`, `tmp/`, `gems/`, `gems/<ruby version>/` | |
| `data/machine-index/index` | JSON `{"version":1,"machines":{...}}`, with `index.lock` |
| `data/checkpoint_cache`, `data/checkpoint_signature`, `data/lock.*.lock`, `data/fp-leases/` | As used |
| `plugins.json`, `aliases`, `license-*.lic` | Optional |

Local data directory (`.vagrant/`):

| Entry | Notes |
|---|---|
| `.vagrant` as a regular **file** | Legacy v1 state (JSON with an `active` map) |
| `rgloader/loader.rb` | Created whenever real Vagrant loads the project |
| `machines/<name>/<provider>/` | `id`, `index_uuid`, `vagrant_cwd`, `creator_uid`, `private_key`, `synced_folders`, `box_meta`, `action_provision`, `action_set_name`, ... |
| `plugins.json`, `plugins/gems/<ruby version>/` | Project-local plugins |

### Detection rule (design recommendation)

1. When vgo creates a state directory, write a vgo-only marker file in it (name to be chosen, for
   example `vgo-state.json`, with a schema version).
2. Before writing to a state path:
   - absent or empty directory: allowed; create the marker first;
   - the path is a regular file: refuse (for `.vagrant`, legacy state);
   - it contains `setup_version` or `rgloader/loader.rb`: refuse, **even if the vgo marker is
     there**, because real Vagrant has used the directory;
   - non-empty without the marker: refuse (this also covers partial or unfamiliar layouts such as
     `machines/` or `data/machine-index/`).
3. vgo must never create `setup_version` or `rgloader/`.
4. Run the check on the resolved path (symlinks, relative `VAGRANT_DOTFILE_PATH`, Windows case),
   and on every run, not only at creation.
5. Refuse with a message naming the directory and the variable that pointed there.

Real Vagrant has no reciprocal protection: pointed at a vgo directory with no `setup_version`, it
writes its own files into it. If vgo reused the `data/machine-index/index` path with a different
`version` value, real Vagrant would report a corrupt index.

Open design point: a user who has `VAGRANT_HOME` set for real Vagrant would be blocked by this rule.
Whether to add a `VGO_HOME` override is for the design to decide. Read-only use of real boxes under
that home is a separate decision.
