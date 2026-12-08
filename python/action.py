#!/usr/bin/env python3
"""ext.action/v1: offline wheel installs in an explicitly selected virtualenv.

The adapter owns wheel metadata, virtualenv identity, pip invocation and installed
metadata inspection. No Ext checkout or Python SDK is needed.
"""
import email.parser
import hashlib
import importlib.metadata
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
from datetime import datetime, timezone
import zipfile

API = 'ext.action/v1'
MAX = 4 << 20
SOURCE_MAX = 64 << 20

def require(value, message='invalid action request'):
    if not value:
        raise ValueError(message)

def text(value):
    return isinstance(value, str) and 0 < len(value.encode('utf-8')) <= 1024 and not any(c in value for c in '\x00\r\n')

def fields(value, names, optional=()):
    require(isinstance(value, dict) and set(names) <= set(value) <= set(names) | set(optional))

def source(value):
    fields(value, ('path', 'sha256'))
    require(text(value['path']) and os.path.isabs(value['path']))
    require(isinstance(value['sha256'], str) and re.fullmatch('[a-f0-9]{64}', value['sha256']))

def intent(value):
    fields(value, ('action', 'scope', 'package', 'version', 'source'))
    require(value['action'] == 'install')
    require(all(text(value[k]) for k in ('scope', 'package', 'version')))
    source(value['source'])

def plan(value):
    fields(value, ('apiVersion', 'intent', 'summary', 'precondition', 'expected', 'privilege'))
    require(value['apiVersion'] == API)
    intent(value['intent'])
    require(text(value['summary']) and text(value['precondition']))
    fields(value['expected'], ('id', 'scope', 'package', 'version'))
    require(text(value['expected']['id']))
    require(all(value['expected'][k] == value['intent'][k] for k in ('scope', 'package', 'version')))
    require(value['privilege'] in ('none', 'elevated'))

def validate(phase, value):
    if phase == 'prepare':
        fields(value, ('apiVersion', 'intent')); intent(value['intent'])
    else:
        fields(value, ('apiVersion', 'plan', 'claim'), ('source',))
        plan(value['plan']); require(text(value['claim']))
        if 'source' in value:
            source(value['source'])
            require(value['source']['sha256'] == value['plan']['intent']['source']['sha256'])
    require(value['apiVersion'] == API)

def unique(pairs):
    result = {}
    for key, value in pairs:
        require(key not in result, 'duplicate JSON key')
        result[key] = value
    return result

def canonical(name):
    return re.sub('[-_.]+', '-', name).lower()

def environment(scope):
    root = Path(scope)
    require(root.is_absolute() and str(root.resolve()) == scope, 'scope must be the canonical absolute virtualenv path')
    config = root / 'pyvenv.cfg'
    require(config.is_file(), 'scope is not a virtualenv')
    require(not re.search(r'include-system-site-packages\s*=\s*true', config.read_text(), re.I), 'virtualenv must exclude system packages')
    python = root / ('Scripts/python.exe' if os.name == 'nt' else 'bin/python')
    require(python.is_file(), 'virtualenv interpreter missing')
    sites = sorted(root.glob('lib/python*/site-packages')) + sorted(root.glob('Lib/site-packages'))
    require(sites, 'virtualenv site-packages missing')
    return root, python, sites

def scan(scope):
    root, python, sites = environment(scope)
    rows = []
    seen = set()
    for d in importlib.metadata.distributions(path=[str(p) for p in sites]):
        name, version = d.metadata['Name'], d.version
        require(text(name) and text(version), 'invalid installed metadata')
        identifier = canonical(name)
        require(identifier not in seen, 'duplicate installed distribution')
        seen.add(identifier)
        row = {'id': identifier, 'scope': scope, 'kind': 'distribution', 'package': name, 'version': version}
        installer = (d.read_text('INSTALLER') or '').strip()
        if installer:
            require(text(installer)); row['attributes'] = {'installer': installer}
        row['provenance'] = {'requested': d.read_text('REQUESTED') is not None}
        rows.append(row)
    require(len(rows) <= 20000, 'too many installed distributions')
    rows.sort(key=lambda r: r['id'])
    stamp = datetime.now(timezone.utc).isoformat().replace('+00:00', 'Z')
    report = {'version': 1, 'scopes': [{'id': scope, 'kind': 'environment', 'location': scope, 'coverage': {'state': 'complete'}, 'observed_at': stamp}], 'installations': rows}
    require(len(json.dumps(report).encode()) < MAX - 1024, 'inventory too large')
    return report

def fingerprint(scope, report):
    root, python, sites = environment(scope)
    identity = [(str(p), p.stat().st_dev, p.stat().st_ino, p.stat().st_mtime_ns) for p in [root, python, root / 'pyvenv.cfg', *sites]]
    raw = json.dumps([identity, report['installations']], sort_keys=True).encode()
    return hashlib.sha256(raw).hexdigest()

def wheel_bytes(src):
    source(src)
    with open(src['path'], 'rb') as f:
        require(os.path.isfile(src['path']), 'source is not a file')
        data = f.read(SOURCE_MAX + 1)
    require(len(data) <= SOURCE_MAX, 'source too large')
    require(hashlib.sha256(data).hexdigest() == src['sha256'], 'source changed')
    return data

def wheel_matches(data, desired):
    import io
    with zipfile.ZipFile(io.BytesIO(data)) as z:
        metadata = [n for n in z.namelist() if n.endswith('.dist-info/METADATA')]
        require(len(metadata) == 1, 'expected one wheel distribution')
        info = z.getinfo(metadata[0]); require(info.file_size <= MAX, 'metadata too large')
        meta = email.parser.BytesParser().parsebytes(z.read(info))
        require(meta['Name'] == desired['package'] and meta['Version'] == desired['version'], 'wheel differs from requested package/version')

def prepare(desired):
    data = wheel_bytes(desired['source']); wheel_matches(data, desired)
    report = scan(desired['scope'])
    identifier = canonical(desired['package'])
    require(not any(r['id'] == identifier for r in report['installations']), 'distribution already installed; create a different intent')
    return {'apiVersion': API, 'intent': desired, 'summary': 'Install ' + desired['package'] + ' ' + desired['version'] + ' in ' + desired['scope'],
            'precondition': fingerprint(desired['scope'], report), 'expected': {'id': identifier, 'scope': desired['scope'], 'package': desired['package'], 'version': desired['version']}, 'privilege': 'none'}

def execute(value):
    approved = value['plan']; desired = approved['intent']
    require(approved['privilege'] == 'none' and 'source' in value, 'execution needs an unprivileged plan and pinned source')
    data = wheel_bytes(value['source']); wheel_matches(data, desired)
    report = scan(desired['scope'])
    require(fingerprint(desired['scope'], report) == approved['precondition'], 'scope changed after approval')
    require(not any(r['id'] == canonical(desired['package']) for r in report['installations']), 'distribution already installed')
    _, python, _ = environment(desired['scope'])
    # Use the bytes just verified, not a second open of the caller's source.
    with tempfile.TemporaryDirectory(prefix='ext-python-action-') as tmp:
        wheel = Path(tmp) / Path(desired['source']['path']).name
        require(wheel.suffix == '.whl', 'expected wheel source')
        wheel.write_bytes(data)
        env = {k: v for k, v in os.environ.items() if not k.startswith(('PIP_', 'PYTHON'))}
        env['PIP_CONFIG_FILE'] = os.devnull
        result = subprocess.run([str(python), '-I', '-m', 'pip', '--isolated', 'install', '--no-index', '--no-deps', '--disable-pip-version-check', '--no-input', str(wheel)], env=env, stdout=sys.stderr, stderr=sys.stderr, timeout=280)
    return {'apiVersion': API, 'outcome': 'applied' if result.returncode == 0 else 'unknown'}

def verify(value):
    expected = value['plan']['expected']
    report = scan(expected['scope'])
    satisfied = any(all(r[k] == expected[k] for k in ('id', 'scope', 'package', 'version')) for r in report['installations'])
    return {'apiVersion': API, 'outcome': 'satisfied' if satisfied else 'not_satisfied', 'inventory': report}

def main():
    args = sys.argv[1:]
    if args[:1] == ['--']: args = args[1:]
    require(len(args) == 1 and args[0] in ('prepare', 'execute', 'verify'))
    data = sys.stdin.buffer.read(MAX + 1); require(len(data) <= MAX, 'request too large')
    value = json.loads(data.decode('utf-8'), object_pairs_hook=unique)
    validate(args[0], value)
    result = prepare(value['intent']) if args[0] == 'prepare' else execute(value) if args[0] == 'execute' else verify(value)
    output = json.dumps(result, separators=(',', ':')).encode()
    require(len(output) <= MAX, 'response too large')
    sys.stdout.buffer.write(output + b'\n')

if __name__ == '__main__':
    try: main()
    except (ValueError, OSError, KeyError, zipfile.BadZipFile, subprocess.TimeoutExpired) as error:
        print('action: ' + str(error), file=sys.stderr); sys.exit(1)
