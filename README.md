# zip

Ext adapters for package managers, runtimes and toolchains.

| Group | Adapters |
| --- | --- |
| Package and version managers | `homebrew`, `nvm` |
| Language runtimes | `node`, `python`, `jvm`, `php` |
| Toolchains and SDKs | `git`, `xcode`, `android` |
| Evaluators | `wasm`, `evm` |

## Relationship to ext

These are [ext](https://github.com/webong/ext) packages. Each directory is one
adapter with its own `ext.json` manifest; ext installs, trusts and invokes it
through the plugin contract. Nothing here is built into ext itself. See ext's
[adapter authoring](https://github.com/webong/ext/blob/main/docs/adapter-authoring.md)
and [package sources](https://github.com/webong/ext/blob/main/docs/source-management.md)
guides.

The history of each adapter was carried over from `webong/ext` when the
adapters moved out of that repository. References like `webong/ext#123` in
older commit messages point at ext's pull requests.

## Inventory

`homebrew`, `nvm`, `python`, `xcode` and `android` serve the installer
operation `inventory` from ext's
[inventory ADR](https://github.com/webong/ext/blob/main/docs/adr-inventory.md):
called with no arguments, each prints one report of what its installer has put
on this machine, by scope, and never runs the installer to do it.

| Adapter | Scopes | Installations |
| --- | --- | --- |
| `homebrew` | each prefix | `formula/<name>` from the Cellar (tap and `requested` from the install receipt, `linked` for keg-only and unlinked kegs), `cask/<token>` from the Caskroom |
| `nvm` | the nvm directory; each version's `lib/node_modules` | `node/<version>`; global npm packages |
| `python` | each interpreter's site directory, user site directories, known virtual environments | distributions from `*.dist-info` (and older `*.egg-info`) |
| `xcode` | `/Applications`, the Command Line Tools, CoreSimulator | Xcode applications, the Command Line Tools, simulator runtimes |
| `android` | each SDK root (`ANDROID_HOME`, `ANDROID_SDK_ROOT`, the default location) | SDK packages from each `package.xml` |

The shell adapters share one report emitter, copied between
`# BEGIN inventory emitter` and `# END inventory emitter` in each script (and
likewise in the PowerShell scripts). It enforces the contract's bounds: what does
not fit is left out and its scope becomes `partial`. Keep the copies identical;
a test checks them.

`conformance/` holds the adapters to the contract. `contract.go` is a copy of
ext's rules, tested against a copy of ext's fixtures; the other tests run every
adapter on this machine and compare its report with the installer's own tool
(`brew`, `npm`, `importlib.metadata`, `xcodebuild`/`simctl`, `sdkmanager`), and
on built directory trees for bounds, unreadable scopes and missing installers.
Tests whose tool is not installed are skipped.

## Development

`go.work` at the root ties the Go modules together:

- Modules here are not tagged; `go.work` resolves them from the tree.
- ext has not tagged several modules these adapters need, so `go.work` pins
  every ext module to one ext commit. Delete that block once ext tags releases.

```sh
go vet ./<adapter>/...
go test ./<adapter>/...
go test ./conformance/...
```

## Releasing

Push a tag `ADAPTER-vX.Y.Z` (for example `homebrew-v0.1.0`). The release workflow
packs the adapter for every target with `scripts/release.sh`, writes `index.json`,
and attaches both to a GitHub release. Users install it with:

```sh
ext source add ADAPTER https://github.com/OWNER/REPO/releases/download/ADAPTER-vX.Y.Z/index.json
ext package install --source ADAPTER
ext package trust ADAPTER
```

Installing from a GitHub release needs an ext with webong/ext#270, which follows
the redirect GitHub answers release downloads with. Run `scripts/release.sh ADAPTER
X.Y.Z DIR` locally to see what a release would publish.
