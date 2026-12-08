# Python installation through an approved Agenda action

`agenda_acceptance.py` prepares a disposable integration fixture for Ext's generic
approved-action host. It uses the real Python adapter and pip to install a tiny
local wheel into a new virtual environment. It never downloads a package or
changes the user's Python installations. Python with `venv`/`ensurepip` is required.

Supply a built Ext CLI and its Plugin shared library. Use a new child directory
inside a temporary directory for each run:

```sh
work=$(mktemp -d)
export EXT_PLUGIN_LIBRARY=/absolute/path/to/libext_plugin_host.dylib
python3 python/agenda_acceptance.py \
  --ext /absolute/path/to/ext --root "$work/fixture" > "$work/fixture.json"
```

Use the library filename for your platform. The script seals, installs and trusts
a temporary copy of the adapter, builds the local wheel, and writes a reviewed
request naming the exact adapter digest, wheel digest, interpreter, inspect
command, installation arguments and verification command. It does not install
the wheel yet. The fixture JSON contains `request` and `effect` absolute paths.

The Ext checkout's generic `scripts/approved-action-acceptance.sh` accepts those
paths; it is test tooling, not a dependency of the adapter package:

```sh
export EXT_ADAPTERS="$PWD"
export EXT_ACTION_REQUEST=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["request"])' "$work/fixture.json")
export EXT_ACTION_EFFECT_PATH=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["effect"])' "$work/fixture.json")
/path/to/ext/scripts/approved-action-acceptance.sh
```

The test proves execution is refused without approval, deliberately exits the
host after pip installs but before recording completion, then recovers the
original claim by inspecting the installed distribution version. Repeated recovery
must leave the installation receipt's file identity and modification time
unchanged. Both install and inspection run through the installed Python adapter.
The native recipe belongs here; Ext's host knows no Python-specific commands.

The fixture directory remains available for inspection. Delete the temporary
`$work` directory when finished. Always prepare a fresh fixture before rerunning:
planning requires the package to be absent, so reusing an installed fixture fails.
