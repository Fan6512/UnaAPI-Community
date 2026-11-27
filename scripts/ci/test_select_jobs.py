import importlib.util
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('selector', Path(__file__).with_name('select-jobs.py'))
selector = importlib.util.module_from_spec(spec)
spec.loader.exec_module(selector)

class EventTests(unittest.TestCase):
    def run_event(self, name, event, failure=False):
        with tempfile.TemporaryDirectory() as directory:
            event_file = Path(directory) / 'event.json'
            output = Path(directory) / 'output'
            event_file.write_text(json.dumps(event))
            env = {'GITHUB_EVENT_NAME': name, 'GITHUB_EVENT_PATH': str(event_file), 'GITHUB_OUTPUT': str(output)}
            effect = subprocess.CalledProcessError(1, 'git') if failure else None
            with patch.dict(os.environ, env, clear=True), patch.object(selector.subprocess, 'check_output', return_value=b'services/business-api/a.go\0', side_effect=effect):
                selector.main()
            return dict(line.split('=') for line in output.read_text().splitlines())

    def test_dispatch_all_missing(self):
        self.assertEqual(self.run_event('workflow_dispatch', {})['g2'], 'false')
        self.assertEqual(self.run_event('workflow_dispatch', {})['business'], 'true')

    def test_explicit_missing(self):
        for scope in ('g2', 'g3'):
            with self.assertRaises(ValueError):
                self.run_event('workflow_dispatch', {'inputs': {'scope': scope}})

    def test_diff_failure_is_conservative(self):
        result = self.run_event('push', {'before': 'a'*40, 'after': 'b'*40}, True)
        for key in ('docs', 'frontend', 'business', 'maintenance', 'observability'):
            self.assertEqual(result[key], 'true')

    def test_draft_and_business(self):
        event = {'pull_request': {'draft': True, 'base': {'sha': 'a'*40}, 'head': {'sha': 'b'*40}}}
        self.assertEqual(set(self.run_event('pull_request', event).values()), {'false'})
        event['pull_request']['draft'] = False
        self.assertEqual(self.run_event('pull_request', event)['business'], 'true')

if __name__ == '__main__':
    unittest.main()
