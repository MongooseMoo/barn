// The workflow owns scheduling; this validates its bounded dedicated selector.
const GROUP = 'barn-bug-discovery';

function campaign() {
  const selected = process.env.FUZZ_CAMPAIGN || 'native-and-toast';
  if (!['native-and-toast', 'native-only'].includes(selected)) throw new Error('Invalid fuzz campaign');
  return selected;
}

function dedicated(config) {
  if (config.FUZZ_RUNNER_POLICY_VERIFIED !== 'true') throw new Error('Dedicated runner policy is not verified');
  const labels = JSON.parse(config.FUZZ_RUNNER_LABELS || 'null');
  if (!Array.isArray(labels) || !labels.length || labels.some(x => typeof x !== 'string' || !x.trim()) ||
      !labels.includes('barn-fuzz') || !labels.includes('self-hosted')) {
    throw new Error('FUZZ_RUNNER_LABELS must explicitly select self-hosted barn-fuzz runners');
  }
  const parallel = Number(config.FUZZ_MAX_PARALLEL || '2');
  // GitHub allows at most 256 jobs in one matrix.
  if (!Number.isInteger(parallel) || parallel < 1 || parallel > 256) {
    throw new Error('FUZZ_MAX_PARALLEL must be a whole number from 1 to 256');
  }
  return {runner: {group: GROUP, labels}, parallel};
}

function configure({context, core}) {
  const selected = campaign();
  const mode = process.env.COMPUTE_MODE;
  if (!['dedicated-once', 'dedicated-continuous'].includes(mode)) throw new Error('Invalid compute mode');
  if (context.ref !== 'refs/heads/master') throw new Error('Dedicated compute requires trusted master');
  const result = dedicated(process.env);
  if (mode === 'dedicated-continuous' && process.env.FUZZ_CONTINUOUS_ENABLED !== 'true') {
    throw new Error('Continuous discovery is stopped');
  }
  core.setOutput('runner', JSON.stringify(result.runner));
  core.setOutput('parallel', result.parallel);
  core.setOutput('campaign', selected);
  core.info(JSON.stringify({mode, campaign: selected, ...result}));
}

const ACCEPT = 'Accept discovery cycle';
const DIFFERENTIAL = 'ToastDifferential';
const SUCCESSOR = 'Submit continuous successor';
// The jobs that compare Barn with Toast, and the two hunts: the one step that
// may fail, and the results file their artifact carries, whose summary.outcome
// is success, inconclusive, or divergence (finding, for the hunts).
const COMPARISONS = [
  {name: DIFFERENTIAL, step: 'Compare retained public source on Barn and Toast',
   results: 'fuzz-differential/results.json'},
  // Barn-written worlds loaded in Toast (scripts/toast_reads_barn_db.py).
  {name: 'ToastReadsBarnDatabase', step: 'Compare Barn-written worlds in Toast',
   results: 'toast-reads-barn-db/results.json'},
  {name: 'ToastCrossEngineCheckpoint', step: 'Resume retained suspended stacks on the other engine',
   results: 'fuzz-cross-engine/results.json'},
  // The package tests under Go's race detector (scripts/race_hunt.py).
  {name: 'RaceHunt', step: 'Hunt data races', results: 'race-hunt/results.json', found: 'finding'},
  // New random transaction histories under Elle (scripts/elle_hunt.py).
  {name: 'ElleHunt', step: 'Hunt isolation anomalies', results: 'elle-hunt/results.json', found: 'finding'},
];
const NOT_LANES = new Set(['Validate compute routing', ACCEPT, SUCCESSOR, ...COMPARISONS.map(c => c.name)]);

// A cycle is accepted when every lane completed measured work and kept its
// evidence. A saved finding or a real divergence leaves its job red and is
// still accepted; setup, zero-work, inconclusive or missing evidence is not.
async function accept({github, context, core}) {
  const selected = campaign();
  const fs = require('node:fs');
  const path = require('node:path');
  const jobs = await github.paginate(github.rest.actions.listJobsForWorkflowRun, {
    ...context.repo, run_id: context.runId, filter: 'latest', per_page: 100
  });
  const census = new Map();
  const walk = directory => {
    for (const entry of fs.readdirSync(directory, {withFileTypes: true})) {
      const file = path.join(directory, entry.name);
      if (entry.isDirectory()) walk(file);
      else if (entry.name === 'census.json') {
        const lane = JSON.parse(fs.readFileSync(file, 'utf8'));
        const memory = path.join(directory, 'memory.json');
        if (fs.existsSync(memory)) lane.memory = JSON.parse(fs.readFileSync(memory, 'utf8'));
        census.set(lane.target, lane);
      }
    }
  };
  if (fs.existsSync('.fuzz/retained')) walk('.fuzz/retained');
  const problems = [];
  // Only a step that found something may fail; a failed upload, cache save
  // or issue report is an evidence failure.
  const lanes = jobs.filter(job => !NOT_LANES.has(job.name));
  if (!lanes.length) problems.push('no native lanes ran');
  for (const job of lanes) {
    const lane = census.get(job.name);
    const source = ['FuzzSourceExecution', 'FuzzStructuredSourceExecution'].includes(job.name);
    const failed = (job.steps || []).filter(s => s.conclusion === 'failure').map(s => s.name);
    const nativeFailed = failed.includes(`Fuzz ${job.name}`);
    const memoryFailed = failed.includes('Check source corpus resource lifetimes');
    if (!['success', 'failure'].includes(job.conclusion)) problems.push(`${job.name}: job ${job.conclusion}`);
    else if (job.conclusion === 'success' && failed.length) problems.push(`${job.name}: success with failed steps`);
    else if (failed.some(name => name !== `Fuzz ${job.name}` &&
      !(source && name === 'Check source corpus resource lifetimes'))) {
      problems.push(`${job.name}: a step other than a discovery producer failed`);
    }
    else if (!lane) problems.push(`${job.name}: no census`);
    else if (!(lane.completed_executions > 0)) problems.push(`${job.name}: zero measured executions`);
    else if (lane.campaign !== (nativeFailed ? 'finding' : 'clean')) {
      problems.push(`${job.name}: campaign ${lane.campaign} with job ${job.conclusion}`);
    }
    if (source && (!lane?.memory?.records?.length ||
      lane.memory.verdict !== (memoryFailed ? 'finding' : 'healthy') ||
      lane.memory.records.some(row => !['healthy', 'leak', 'retained-growth'].includes(row.verdict)))) {
      problems.push(`${job.name}: incomplete memory replay evidence`);
    }
    if (job.conclusion === 'failure' && failed.length === 0) problems.push(`${job.name}: failure without a failed step`);
  }
  const outcomes = {};
  for (const {name, step, results, found = 'divergence'} of COMPARISONS) {
    const comparison = jobs.find(job => job.name === name);
    const outcome = fs.existsSync(results) ? JSON.parse(fs.readFileSync(results, 'utf8')).summary?.outcome : undefined;
    outcomes[name] = selected === 'native-only' ? 'not-run-native-only' : outcome ?? null;
    if (selected === 'native-only') {
      if (comparison?.conclusion !== 'skipped' || fs.existsSync(results)) {
        problems.push(`${name}: native-only requires a skipped comparison with no results`);
      }
    } else if (!comparison || !['success', 'failure'].includes(comparison.conclusion)) {
      problems.push(`${name}: job ${comparison?.conclusion ?? 'missing'}`);
    } else {
      // The comparison step may fail with a finding; no other step may.
      const failed = (comparison.steps || []).filter(s => s.conclusion === 'failure').map(s => s.name);
      const stepFailed = failed.includes(step);
      if (failed.some(s => s !== step) || (comparison.conclusion === 'failure') !== stepFailed) {
        problems.push(`${name}: a step other than the comparison failed`);
      } else if (outcome !== (stepFailed ? found : 'success')) {
        problems.push(`${name}: outcome ${outcome ?? 'missing'} with step ${stepFailed ? 'failure' : 'success'}`);
      }
    }
  }
  // scripts/fuzz_builtin_census.py: a builtin that lost its last compared
  // program and conformance test, or a listed one that gained coverage.
  const censusFile = 'fuzz-differential/builtin-census.json';
  if (selected === 'native-and-toast') {
    const builtins = fs.existsSync(censusFile) ? JSON.parse(fs.readFileSync(censusFile, 'utf8')) : undefined;
    if (!Array.isArray(builtins?.newly_zero) || !Array.isArray(builtins?.newly_covered)) {
      problems.push(`${DIFFERENTIAL}: no builtin census`);
    } else {
      if (builtins.newly_zero.length) {
        problems.push(`builtin census: no compared program or conformance test calls ${builtins.newly_zero.join(', ')}`);
      }
      if (builtins.newly_covered.length) {
        problems.push(`builtin census: ${builtins.newly_covered.join(', ')} gained coverage; ` +
          'remove from scripts/fuzz_zero_coverage_builtins.txt');
      }
    }
  }
  core.info(JSON.stringify({campaign: selected, lanes: lanes.length,
    differential: outcomes[DIFFERENTIAL], comparisons: outcomes, problems}));
  if (problems.length) throw new Error(`Cycle not accepted: ${[...new Set(problems)].join('; ')}`);
}

const CONTINUOUS = new Map([
  ['Nightly fuzz / dedicated-continuous', 'native-and-toast'],
  ['Nightly fuzz / dedicated-continuous / native-only', 'native-only']
]);
// Only dedicated cycles compete with a successor: legacy runs (the nightly
// workstation dispatch) use their own concurrency group and runner pool.
const dedicatedRun = run => run.display_title?.startsWith('Nightly fuzz / dedicated-');

async function accepted(github, context, runId) {
  const jobs = await github.paginate(github.rest.actions.listJobsForWorkflowRun, {
    ...context.repo, run_id: runId, filter: 'latest', per_page: 100
  });
  return jobs.some(job => job.name === ACCEPT && job.conclusion === 'success');
}

async function dedicatedCycleActive(github, context) {
  for (const status of ['queued', 'in_progress', 'waiting', 'pending', 'requested']) {
    const runs = await github.paginate(github.rest.actions.listWorkflowRuns, {
      ...context.repo, workflow_id: 'fuzz.yml', event: 'workflow_dispatch', status, per_page: 100
    });
    if (runs.some(run => run.id !== context.runId && dedicatedRun(run))) return true;
  }
  return false;
}

async function dispatchSuccessor(github, context, selected) {
  await github.rest.actions.createWorkflowDispatch({
    ...context.repo, workflow_id: 'fuzz.yml', ref: 'master',
    inputs: {'compute-mode': 'dedicated-continuous', campaign: selected}
  });
}

// The last job of every continuous cycle submits the next one, accepted or not
// (Q, 2026-11-10: "Restart after any cycle"). A separate workflow_run
// controller cannot: GitHub creates no completion event for a run dispatched
// with GITHUB_TOKEN, so runs 42766490058 and 42897395293, both dispatched by
// the controller, ended with no controller run and the chain stopped. A
// GITHUB_TOKEN workflow_dispatch does create the successor run.
async function successor({github, context, core}) {
  const selected = campaign();
  if (context.eventName !== 'workflow_dispatch' || context.ref !== 'refs/heads/master' ||
      process.env.COMPUTE_MODE !== 'dedicated-continuous') {
    throw new Error('A successor follows only a trusted master continuous dispatch');
  }
  // Job-level vars are read when this job starts, after the cycle's lanes.
  if (process.env.FUZZ_CONTINUOUS_ENABLED !== 'true') {
    core.info('Continuous discovery is stopped; no successor submitted');
    return;
  }
  dedicated(process.env);
  if (await dedicatedCycleActive(github, context)) {
    core.info('Another dedicated fuzz cycle already exists; no successor submitted');
    return;
  }
  await dispatchSuccessor(github, context, selected);
  core.info(`Submitted one dedicated successor (acceptance ${process.env.ACCEPT_RESULT || 'unknown'})`);
}

// fuzz-controller.yml's completion path. GitHub fires it only for a cycle that
// a person dispatched; that cycle's own successor job usually submits first,
// and then this finds the newer dispatch and does nothing. It covers a cycle
// whose fuzz.yml predates the successor job or whose successor job failed.
async function replenish({github, context, core}) {
  const source = context.payload.workflow_run;
  const selected = CONTINUOUS.get(source?.display_title);
  if (context.eventName !== 'workflow_run' || context.ref !== 'refs/heads/master' ||
      source?.event !== 'workflow_dispatch' || source.head_branch !== 'master' ||
      source.path !== '.github/workflows/fuzz.yml' || !['success', 'failure'].includes(source.conclusion) ||
      !selected ||
      source.head_repository?.full_name !== `${context.repo.owner}/${context.repo.repo}`) {
    throw new Error('Replenishment requires a completed trusted continuous dispatch');
  }
  // This is a new completed-event run: its vars are evaluated independently
  // of the finished campaign. No variables API permission or extra token.
  if (process.env.FUZZ_CONTINUOUS_ENABLED !== 'true') {
    core.info('Continuous discovery is stopped; no successor submitted');
    return;
  }
  dedicated(process.env);
  const {data: latest} = await github.rest.actions.listWorkflowRuns({
    ...context.repo, workflow_id: 'fuzz.yml', event: 'workflow_dispatch', per_page: 100
  });
  if (latest.workflow_runs.find(dedicatedRun)?.id !== source.id) {
    core.info('A newer dedicated fuzz dispatch exists; no successor submitted');
    return;
  }
  if (await dedicatedCycleActive(github, context)) {
    core.info('Another dedicated fuzz cycle already exists; no successor submitted');
    return;
  }
  const verdict = await accepted(github, context, source.id) ? 'accepted' : 'not accepted';
  await dispatchSuccessor(github, context, selected);
  core.info(`Submitted one dedicated successor (${verdict})`);
}

// Gives a cycle's successor job this long before the watchdog acts.
const WATCHDOG_GRACE_MS = 30 * 60 * 1000;

// Scheduled recovery for a chain that lost its successor (a successor job that
// never ran or failed, or a dispatch lost during a runner outage). GitHub runs
// this schedule rarely (2 of about 34 due runs on 2026-11-10), so it is only
// a backup to the successor job.
async function watchdog({github, context, core}) {
  if (context.eventName !== 'schedule' || context.ref !== 'refs/heads/master') {
    throw new Error('The watchdog runs only on the master schedule');
  }
  if (process.env.FUZZ_CONTINUOUS_ENABLED !== 'true') {
    core.info('Watchdog: continuous discovery is stopped; nothing to do');
    return;
  }
  dedicated(process.env);
  if (await dedicatedCycleActive(github, context)) {
    core.info('Watchdog: a dedicated cycle is queued or running; chain is alive');
    return;
  }
  const {data: latest} = await github.rest.actions.listWorkflowRuns({
    ...context.repo, workflow_id: 'fuzz.yml', event: 'workflow_dispatch', per_page: 100
  });
  const last = latest.workflow_runs.find(run => CONTINUOUS.has(run.display_title));
  if (!last) {
    core.info('Watchdog: no continuous cycle in the latest 100 dispatches; nothing to resume');
    return;
  }
  const idle = Date.now() - Date.parse(last.updated_at);
  if (idle < WATCHDOG_GRACE_MS) {
    core.info(`Watchdog: cycle ${last.id} ended ${Math.round(idle / 60000)} min ago; replenish still has time`);
    return;
  }
  const verdict = await accepted(github, context, last.id) ? 'accepted' : 'not accepted';
  await dispatchSuccessor(github, context, CONTINUOUS.get(last.display_title));
  core.info(`Watchdog: resumed the chain after cycle ${last.id} (${verdict}); submitted one dedicated successor`);
}

module.exports = {dedicated, configure, accept, successor, replenish, watchdog};
