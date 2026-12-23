# Design note: running Ruby in a Vagrantfile

Proposed, 2026-12-23. Nothing here is built. If accepted, it replaces the part of
[ADR-005](DECISIONS.md#adr-005-native-parser-for-a-ruby-subset-accepted) that says
no code runs while vgo reads a configuration.

## The problem

vgo reads a simple part of Ruby and never runs it. In a sample of 223 examples from
Vagrant's documentation, about 10% need more: `if`, `ENV[...]`, loops with
calculations, `require`, `File.read`. Real projects probably need it more often.
Triggers with Ruby blocks cannot work at all.

## Recommendation

1. Keep the present reader as the first choice. It needs no Ruby and runs no code.
2. For a file it cannot read, use the **Ruby installed on the computer**, only after
   the user has said that they trust the project.
3. Do not try to load Vagrant's Ruby plugins.
4. Never run the Ruby in a box.

## Installed Ruby or embedded interpreter

| | Installed Ruby | mruby inside vgo | CRuby as WebAssembly inside vgo |
|---|---|---|---|
| Same language as Vagrant | Yes | No: no `require` at run time, other differences | Yes |
| Gems and `require` | Yes | Only what is built in | Files yes; gems with C code are doubtful |
| Backticks, `system`, sockets, threads | Yes | Depends on what is built in | No |
| User must install something | Yes, Ruby | No | No |
| Fits vgo's build | Yes, a separate program | No: the Go bindings need cgo, which the releases turn off | Yes, with a runtime such as wazero; a much larger program |
| Can be kept away from the computer | No | Partly | Yes: it gets only the files and variables vgo gives it |

There is also `go-embedded-ruby/ruby`, a Ruby written in Go without cgo. It is new.
How complete and how well maintained it is has not been checked.

**Installed Ruby** is the only choice that runs existing files as Vagrant does.
mruby would fail on many of the same files that vgo refuses today, only later and
with stranger messages. WebAssembly is the interesting second step: it could run
files that only calculate, without asking for trust. It needs a trial first, for
size, start time and how many real files work.

### How it would work

- vgo starts `ruby` as a separate process with a small script of its own. The script
  offers `Vagrant.configure` and a `config` object that writes down what is set, and
  sends that to vgo as JSON.
- vgo checks the result with the same rules as every other configuration. An unknown
  setting stays an error with a line number.
- Settings can depend on the machine and the provider, so the script keeps the blocks
  and runs them in Vagrant's order when vgo asks.
- Ruby triggers need the process to stay alive while the command runs. Their blocks
  get a small `env` and `machine`, not all of Vagrant's objects. This comes last.
- The oldest supported Ruby would be 3.3, as for Vagrant itself.
- Without Ruby, the message says what the file needs and offers `Vagrantfile.hcl`.

## What happens to plugins

- **Ruby plugins still do not work, with either choice.** They change Vagrant's own
  classes and the steps of its actions. To run them, vgo would have to contain
  Vagrant.
- `Vagrant.has_plugin?("x")` answers for vgo's plugins. For a Ruby plugin it is
  false, so files that ask first keep working.
- Settings of a missing plugin, such as `config.vbguest`, are an error that names the
  plugin. Ignoring them would hide that something is missing.
- `config.vagrant.plugins` never installs anything.
- vgo's Go plugins do not change. Ruby plugins that many people use can be written
  again as Go plugins.

## Security

Today it is safe to run `vgo status` or `vgo validate` in a project from a stranger:
the file is only read. **With Ruby, reading the file can do anything the user can do**:
read SSH keys, install programs, send files away. Vagrant has always worked so, but
for vgo it would be new.

Rules, if this is built:

1. **Off until trusted.** The first time, vgo shows the path and asks. The answer is
   kept in the vgo home, with a checksum of the file. A changed file asks again.
2. **Without a terminal the answer is no**, unless a flag or variable says yes, for
   CI.
3. **Boxes never run Ruby.** They are downloads. What
   [ADR-034](DECISIONS.md#adr-034-what-a-box-may-set) forbids them stays forbidden.
4. **Tab completion never runs Ruby.** Neither does anything else that starts without
   the user asking for it.
5. `ruby` is taken from the `PATH` by its full path, never from the project directory.
   `RUBYOPT` and `RUBYLIB` are not passed on: they load code.
6. A time limit, and Ctrl-C ends the process.
7. What Ruby prints goes through the filter that hides secrets.

What these rules do not do:

- The question is not a sandbox. After "yes", the file has all the user's rights.
- The checksum covers the `Vagrantfile`, not the files that it loads with
  `require_relative` or reads. vgo can show those it notices, but not find all.
- Environment variables with secrets are visible to the file. Real files need
  `ENV`, so removing them would break what this is for.

## Order of work

1. Ask, remember, and read with the installed Ruby: settings only.
2. Compare with real Vagrant on a set of real files.
3. Ruby triggers.
4. A trial of WebAssembly for files that only calculate.

## To decide

- Is it acceptable that trusted projects run code while vgo reads them?
- Is "ask once for each version of the file" right, or once for each project? The
  second asks less and protects less.
- Is it acceptable that Ruby plugins stay unsupported? "All features of Vagrant" would
  then mean without its plugins.

## Sources

[Limitations of mruby](https://mruby.org/docs/api/file.limitations.html),
[Ruby's notes on WebAssembly](https://git.ruby-lang.org/ruby.git/plain/wasm/README.md?h=v3_3_8),
[go-mruby](https://github.com/mattn/go-mruby),
[wazero](https://wazero.io/),
[go-embedded-ruby](https://pkg.go.dev/github.com/go-embedded-ruby/ruby).
