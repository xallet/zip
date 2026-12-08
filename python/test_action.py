import copy
import importlib.util
import json
import os
from pathlib import Path
import unittest

spec = importlib.util.spec_from_file_location('python_action', Path(__file__).with_name('action.py'))
action = importlib.util.module_from_spec(spec)
spec.loader.exec_module(action)

class ActionContract(unittest.TestCase):
    def test_shared_requests(self):
        root = os.environ.get('EXT_SYSTEM_TESTDATA')
        if not root:
            self.skipTest('set EXT_SYSTEM_TESTDATA to caller-supplied contract fixtures')
        fixture = json.loads((Path(root) / 'action/v1/cases.json').read_text())
        tested = 0
        for case in fixture['cases']:
            kind = case['kind']
            if kind not in ('prepare', 'plan', 'invocation'):
                continue
            with self.subTest(case=case['name']):
                tested += 1
                try:
                    if kind == 'plan': action.plan(case['input'])
                    else: action.validate('prepare' if kind == 'prepare' else 'verify', case['input'])
                    valid = True
                except ValueError:
                    valid = False
                self.assertEqual(valid, case['valid'])
        self.assertGreaterEqual(tested, 8)

    def test_duplicate_keys_rejected(self):
        with self.assertRaises(ValueError):
            json.loads('{"apiVersion":"ext.action/v1","apiVersion":"ext.action/v1"}', object_pairs_hook=action.unique)

    def test_elevation_cannot_execute(self):
        with self.assertRaises(ValueError):
            action.execute({'plan': {'privilege': 'elevated', 'intent': {}}, 'source': {}})

    def test_target_scope_required(self):
        with self.assertRaises(ValueError):
            action.environment('relative-scope')

if __name__ == '__main__':
    unittest.main()
