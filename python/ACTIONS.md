# Approved Python installation

The Python installer declares `action` alongside `inventory` on `ext.adapter/2.0`.
Its `action -- prepare|execute|verify` operations implement `ext.action/v1` using
`action.py`, a standard-library-only helper shipped inside the sealed package.

The initial profile accepts a pinned local `.whl`, an exact metadata name and
version, and a canonical absolute virtualenv path as scope. The environment must
exist, exclude system packages and not already contain the distribution. Prepare
inspects the wheel and scope without changing them. Execute rechecks the scope
fingerprint and source hash, then installs the verified bytes using the target
interpreter's pip with no index and no dependency resolution. Verify reads all
installed metadata in the target scope and returns the existing inventory wire
format. No privileged or global installation is supported.

CTX owns approval and durable claim recovery. A claim string alone is not a
permission to execute. This adapter's metadata verification establishes installed
name/version; it does not claim a full installed-file integrity audit or infer
which external actor installed it.

Run `python3 -m unittest discover -s python -p test_action.py`. Set
`EXT_SYSTEM_TESTDATA` to caller-supplied Ext fixtures to additionally check shared
request/plan cases; no Ext imports or checkout paths are stored in this package.

`python/agenda_acceptance.py --action-contract --ext /path/to/ext --root /new/path`
creates a disposable virtualenv, local test wheel and trusted installed adapter,
then emits an `ext.action/v1` request instead of a native command recipe. Ext's
opt-in `scripts/ctx-action-acceptance.sh` consumes it for CLI and embedded-host
acceptance. The original example recipe mode remains available without the flag.
