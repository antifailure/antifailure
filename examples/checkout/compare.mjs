import assert from 'node:assert/strict';
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { parseReport } from '../../console/lib/reportblocks.ts';
import { decodeReport } from '../../web/apps/api/src/github/lifecycle.ts';
import { commentBody, shaOfComment } from '../../web/apps/api/src/github/render.ts';
import { stateFromReport } from '../../web/apps/api/src/github/states.ts';

const pass = ['1', '0', '0'];
const fail = ['0', '1', '0'];
const missing = ['0', '0', '1'];
const cases = [
  ['correct', pass, pass, 'Ready to merge', 'ready'],
  ['duplicate', pass, fail, 'Not ready to merge', 'not_ready', 'saved 2 orders instead of one'],
  ['migration', missing, missing, 'Not ready to merge', 'not_ready', 'database change stopped'],
  ['cancelled', missing, missing, 'Could not tell if this is ready to merge', 'could_not_tell', 'run was cancelled'],
  ['page-failed', fail, pass, 'Not ready to merge', 'not_ready'],
  ['database-unavailable', pass, missing, 'Could not tell if this is ready to merge', 'could_not_tell', 'database stopped answering'],
];

for (const [name, app, database, title, answer, reason] of cases) {
  const dir = join(process.argv[2], name + '-1');
  const read = file => readFileSync(join(dir, file), 'utf8');
  const data = JSON.parse(read('report.json'));
  const md = read('report.md');
  const terminal = read('terminal.txt');
  const { counts } = decodeReport(data, md);
  const state = stateFromReport(counts);
  const github = commentBody({
    state, reportMarkdown: md, headSha: data.Commit, attempt: 1, timedOut: false,
    detail: null, envId: null, teardown: 'none', consoleBase: null, checksUnavailable: null,
  });
  const blocks = parseReport(md);
  const heading = 'Antifailure: ' + title;
  assert.equal(data.Commit, process.env.AF_CHECKOUT_COMMIT);
  assert.equal(shaOfComment(github), data.Commit);
  assert.equal(data.conclusion.answer, answer);
  assert.equal(state === 'passed', answer === 'ready');
  const task = data.Workflows?.[0];
  const rule = data.Invariants?.[0];
  assert.deepEqual(task ? task.Verdict === 'pass' ? pass : fail : missing, app);
  assert.deepEqual(!rule || rule.Error ? missing : rule.Held ? pass : fail, database);
  const rows = [['App', ...app], ['Database', ...database]];
  for (const output of [terminal, github]) {
    assert.ok(output.includes('### ' + heading));
    assert.ok(output.includes(data.Commit.slice(0, 7)));
    for (const row of rows) assert.ok(output.includes('| ' + row.join(' | ') + ' |'));
  }
  assert.equal(blocks.find(b => b.kind === 'heading').text, heading);
  assert.deepEqual(blocks.find(b => b.kind === 'table').rows, rows);
  assert.ok(JSON.stringify(blocks).includes(data.Commit.slice(0, 7)));
  if (reason) {
    for (const output of [terminal, JSON.stringify(data), github, JSON.stringify(blocks)]) {
      assert.ok(output.includes(reason), name + ': missing ' + reason);
    }
  }
  writeFileSync(join(dir, 'github.md'), github);
  writeFileSync(join(dir, 'console.json'), JSON.stringify(blocks, null, 2));
  console.log(name + ': terminal, JSON, GitHub and console agree. ' + title);
}
