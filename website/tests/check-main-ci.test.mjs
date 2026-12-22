import test from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';

// Runs the real deployment guard with a stubbed fetch, so no network or token is needed.
const guard = fileURLToPath(new URL('../scripts/check-main-ci.mjs', import.meta.url));
const stub = 'data:text/javascript,' + encodeURIComponent(
  `globalThis.fetch = async (url) => {
     process.stdout.write('FETCH ' + url + '\\n');
     return { ok: true, status: 200, json: async () => JSON.parse(process.env.STUB_BODY) };
   };`
);
const sha = 'a'.repeat(40);
const required = ['ci', 'docs-foundation', 'docs-brand-review', 'docs-quickstart',
  'docs-build-candidate', 'docs-performance', 'docs-starters'];
const green = (name, id) => ({ id, name, head_sha: sha, head_branch: 'main', event: 'push',
  status: 'completed', conclusion: 'success', run_attempt: 1 });
const allGreen = required.map((name, i) => green(name, i + 1));
const context = { GITHUB_REPOSITORY: 'ruxbase/ruxbase', GITHUB_REF: 'refs/heads/main', GITHUB_SHA: sha,
  GH_TOKEN: 'stub-token' };

function runGuard(overrides = {}, runs = allGreen) {
  const env = { ...context, ...overrides, STUB_BODY: JSON.stringify({ total_count: runs.length, workflow_runs: runs }) };
  return spawnSync(process.execPath, ['--import', stub, guard], { env, encoding: 'utf8' });
}

function assertRejectedBeforeFetch(result) {
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /Invalid main deployment context/);
  assert.doesNotMatch(result.stdout, /FETCH/);
}

test('deployment guard accepts the canonical repository on an exact green main', () => {
  const result = runGuard();
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /FETCH https:\/\/api\.github\.com\/repos\/ruxbase\/ruxbase\/actions\/runs\?/);
  for (const name of required) assert.ok(result.stdout.includes('Exact main CI verified: ' + name + ' '), name);
});

for (const repository of ['AbdullahZaher/ruxbase', 'abdullahzaher/ruxbase', 'someone-else/ruxbase',
  'ruxbase/ruxbase-fork', 'Ruxbase/Ruxbase', 'ruxbase/benchmarks', '']) {
  test('deployment guard rejects repository ' + JSON.stringify(repository), () => {
    assertRejectedBeforeFetch(runGuard({ GITHUB_REPOSITORY: repository }));
  });
}

for (const ref of ['refs/heads/develop', 'refs/heads/main-hotfix', 'refs/heads/feature/main',
  'refs/tags/v1.0.0', 'refs/pull/1/merge', 'main', '']) {
  test('deployment guard rejects ref ' + JSON.stringify(ref), () => {
    assertRejectedBeforeFetch(runGuard({ GITHUB_REF: ref }));
  });
}

test('deployment guard rejects a missing token or a malformed commit', () => {
  assertRejectedBeforeFetch(runGuard({ GH_TOKEN: '' }));
  for (const bad of ['abc123', 'A'.repeat(40), sha + '0', '']) assertRejectedBeforeFetch(runGuard({ GITHUB_SHA: bad }));
});

const withRun = (name, change) => allGreen.map(run => (run.name === name ? { ...run, ...change } : run));
const notGreen = {
  'a required workflow is missing': allGreen.filter(run => run.name !== 'ci'),
  'a run failed': withRun('ci', { conclusion: 'failure' }),
  'a run is still in progress': withRun('ci', { status: 'in_progress', conclusion: null }),
  'the run is for another commit': withRun('ci', { head_sha: 'b'.repeat(40) }),
  'the run is for another branch': withRun('ci', { head_branch: 'feature' }),
  'the run is a pull request run': withRun('ci', { event: 'pull_request' }),
  'a newer run failed after an older success': [...allGreen, { ...green('ci', 100), conclusion: 'failure' }],
};
for (const [reason, runs] of Object.entries(notGreen)) {
  test('deployment guard rejects when ' + reason, () => {
    const result = runGuard({}, runs);
    assert.notEqual(result.status, 0);
    assert.match(result.stderr, /Required exact-main workflow not green: ci/);
  });
}
