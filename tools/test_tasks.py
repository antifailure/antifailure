import json
import subprocess
import sys
import tempfile
import unittest
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path


class Tasks(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.command = [sys.executable, str(Path(__file__).resolve().with_name('tasks.py')),
                        '--db', str(self.root / 'tasks.sqlite')]

    def call(self, *args, cwd=None):
        return subprocess.run([*self.command, *args], capture_output=True, text=True, cwd=cwd)

    def ok(self, *args, cwd=None):
        result = self.call(*args, cwd=cwd)
        self.assertEqual(result.returncode, 0, result.stderr)
        return json.loads(result.stdout)

    def snapshot(self, entries):
        path = self.root / 'tasks.json'
        path.write_text(json.dumps(entries))
        return str(path)

    def test_worktrees_share_claims(self):
        def git(*args):
            subprocess.run(['git', *args], check=True, cwd=self.root, capture_output=True)

        git('clone', '--shared', '--no-checkout', str(Path(__file__).resolve().parents[1]), '.')
        git('worktree', 'add', '--no-checkout', '--detach', 'second')
        self.command = self.command[:2]
        self.ok('add', '1', 'Check totals', cwd=self.root)
        self.ok('claim', '1', 'ana', cwd=self.root / 'second')
        self.assertEqual(self.ok('list', cwd=self.root)[0]['owner'], 'ana')

    def test_one_claim_wins(self):
        self.ok('add', '1', 'Check totals')
        with ThreadPoolExecutor(2) as pool:
            results = pool.map(lambda owner: self.call('claim', '1', owner), ['ana', 'bo'])
            self.assertEqual(sorted(r.returncode for r in results), [0, 1])
        self.assertEqual(self.ok('list')[0]['rev'], 2)

    def test_handoff_and_changes_only(self):
        self.ok('add', '1', 'Check totals')
        self.ok('add', '2', 'Check tax')
        self.ok('claim', '1', 'ana')
        self.assertNotEqual(self.call('update', '1', 'bo', 'done', 'OK').returncode, 0)
        self.ok('update', '1', 'ana', 'blocked', 'Need invoice')
        self.ok('update', '1', 'ana', 'open', 'Use invoice 2')
        self.assertEqual(self.ok('claim', '1', 'bo')['note'], 'Use invoice 2')
        done = self.ok('update', '1', 'bo', 'done', 'Totals match')
        self.assertEqual(self.ok('list', '--since', '3'), [done])
        self.assertEqual(self.ok('list', '--since', str(done['rev'])), [])
        self.assertNotEqual(self.call('claim', '1', 'ana').returncode, 0)

    def test_sync_replay_and_partial_update(self):
        seed = self.snapshot([dict(id='1', title='Check totals')])
        self.ok('sync', seed)
        claim = self.ok('claim', '1', 'ana')
        self.assertEqual(self.ok('sync', seed), [])
        path = self.snapshot([dict(id='1', rev=claim['rev'], title='Check tax')])
        changed, = self.ok('sync', path)
        self.assertEqual(changed['owner'], 'ana')
        self.assertEqual(changed['title'], 'Check tax')
        self.assertEqual(self.ok('sync', path), [])
        noted, = self.ok('sync', self.snapshot([dict(id='1', rev=changed['rev'], note='Use invoice 2')]))
        self.assertEqual((noted['title'], noted['owner'], noted['note']), ('Check tax', 'ana', 'Use invoice 2'))
        self.assertEqual(self.ok('sync', self.snapshot(self.ok('list'))), [])

    def test_sync_rolls_back_conflicts(self):
        original = self.ok('add', '1', 'Check totals')
        claim = self.ok('claim', '1', 'ana')
        new = dict(id='2', title='Check tax')
        for bad in (original, dict(claim, owner='bo'), new, dict(claim, status='unknown'),
                    dict(claim, note='two\nlines'), dict(claim, rev=True), dict(claim, title=''),
                    dict(id='3', note='No title'), {}):
            result = self.call('sync', self.snapshot([new, bad]))
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual(self.ok('list'), [claim])
