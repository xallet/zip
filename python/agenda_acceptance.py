#!/usr/bin/env python3
"""Prepare a disposable real Python install for Ext's generic Agenda acceptance.

No network access or global installation. Prints the request/effect paths for
EXT_ACTION_REQUEST and EXT_ACTION_EFFECT_PATH. The caller supplies the built Ext
CLI and EXT_PLUGIN_LIBRARY; no imports from an Ext checkout are used.
"""
import argparse
import base64
import csv
import ctypes
import hashlib
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import zipfile

p = argparse.ArgumentParser(description=__doc__)
p.add_argument('--ext', required=True)
p.add_argument('--root', required=True)
p.add_argument('--action-contract', action='store_true', help='emit the ext.action/v1 intent instead of an example recipe')
a = p.parse_args()
root = Path(a.root).resolve()
root.mkdir(mode=0o700)  # refuse reusing a previously installed fixture
adapter = Path(__file__).resolve().parent
venv = root / 'venv'
subprocess.run([sys.executable, '-m', 'venv', str(venv)], check=True)
python = venv / ('Scripts/python.exe' if os.name == 'nt' else 'bin/python')
wheel = root / 'ext_agenda_acceptance-1.0.0-py3-none-any.whl'
dist = 'ext_agenda_acceptance-1.0.0.dist-info'
files = {
    'ext_agenda_acceptance/__init__.py': b'VALUE = "approved local install"\n',
    f'{dist}/METADATA': b'Metadata-Version: 2.1\nName: ext-agenda-acceptance\nVersion: 1.0.0\n',
    f'{dist}/WHEEL': b'Wheel-Version: 1.0\nGenerator: agenda-acceptance\nRoot-Is-Purelib: true\nTag: py3-none-any\n',
}
records = io.StringIO()
writer = csv.writer(records)
for name, data in files.items():
    digest = base64.urlsafe_b64encode(hashlib.sha256(data).digest()).decode().rstrip('=')
    writer.writerow([name, 'sha256=' + digest, len(data)])
writer.writerow([f'{dist}/RECORD', '', ''])
files[f'{dist}/RECORD'] = records.getvalue().encode()
with zipfile.ZipFile(wheel, 'w') as z:
    for name, data in files.items():
        z.writestr(name, data)
env = {k: v for k, v in os.environ.items() if not k.startswith('EXT_')}
env['EXT_HOME'] = str(root / 'ext-home')
env['EXT_PLUGIN_LIBRARY'] = os.environ['EXT_PLUGIN_LIBRARY']
archive = root / 'python.zip'
def ext(*args):
    subprocess.run([a.ext, *args], env=env, check=True, stdout=sys.stderr)
ext('package', 'pack', str(adapter), '--output', str(archive))
ext('package', 'install', str(archive), '--sha256', hashlib.sha256(archive.read_bytes()).hexdigest())
ext('package', 'trust', 'python')
package = root / 'ext-home/packages/python'
lib = ctypes.CDLL(os.environ['EXT_PLUGIN_LIBRARY'])
lib.ext_plugin_directory_digest.argtypes = [ctypes.c_char_p, ctypes.POINTER(ctypes.c_ubyte)]
lib.ext_plugin_directory_digest.restype = ctypes.c_int
digest = (ctypes.c_ubyte * 32)()
code = lib.ext_plugin_directory_digest(os.fsencode(package), digest)
if code:
    raise RuntimeError(f'package digest failed: {code}')
probe = 'import importlib.metadata as m\ntry: print(m.version("ext-agenda-acceptance"))\nexcept m.PackageNotFoundError: print("absent")'
read = {'operation': 'run', 'arguments': ['-I', '-c', probe], 'real_command': str(python)}
request = {
    'package': str(package), 'manifest': 'ext.json', 'package_digest': bytes(digest).hex(),
    'transport': 'adapter', 'contract': {'name': 'ext.adapter', 'version': '2.0'},
    'inspect': read, 'verify': read,
    'execute': {'operation': 'run', 'arguments': ['-I', '-m', 'pip', 'install', '--no-index', '--no-deps', '--disable-pip-version-check', str(wheel)], 'real_command': str(python)},
    'before': 'absent', 'after': '1.0.0',
    'inputs': [{'path': str(wheel), 'sha256': hashlib.sha256(wheel.read_bytes()).hexdigest()}],
}
if a.action_contract:
    request = {'apiVersion': 'ext.action/v1', 'intent': {
        'action': 'install', 'scope': str(venv), 'package': 'ext-agenda-acceptance', 'version': '1.0.0',
        'source': {'path': str(wheel), 'sha256': hashlib.sha256(wheel.read_bytes()).hexdigest()}}}
request_path = root / 'request.json'
request_path.write_text(json.dumps(request, indent=2))
site = subprocess.check_output([str(python), '-I', '-c', 'import sysconfig; print(sysconfig.get_path("purelib"))'], text=True).strip()
print(json.dumps({'request': str(request_path), 'effect': str(Path(site) / dist / 'INSTALLER')}))
