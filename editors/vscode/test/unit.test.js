'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { afterEach, test } = require('node:test');
const { fake, until } = require('./fake.js');

let ui;
let dir;

// begin activates the extension with a stand-in for hcc, whose events the
// test writes.
function begin(settings = {}) {
  dir = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'hc-')));
  const hcc = path.join(dir, 'hcc');
  fs.writeFileSync(hcc, `#!/bin/sh
cd '${dir}'
echo "$@" >> calls
case $1 in
watch) exec tail -n +1 -f events ;;
status) cat status.json ;;
restart | patch) [ ! -e broken ] || { echo 'hcc ✗ the build failed (exit status 1); the program goes on' >&2; exit 1; } ;;
esac
`, { mode: 0o755 });
  fs.writeFileSync(path.join(dir, 'events'), '');
  fs.writeFileSync(path.join(dir, 'main.cpp'), '#include "a.h"\n\t\treturn nope;\n  /* é中😀 */ wrong();\n');
  ui = fake(dir, { hcc, ...settings });
  ui.extension.activate({ subscriptions: [] });
}

afterEach(() => {
  ui.extension.deactivate();
  fs.rmSync(dir, { recursive: true, force: true });
});

const send = (e) => fs.appendFileSync(path.join(dir, 'events'), JSON.stringify({ hcc: 7, version: 1, ...e }) + '\n');
const status = (more = {}) => ({ event: 'attached', status: { hcc: 7, pid: 8, program: '/x/app', state: 'running', files: 3, ...more } });
const says = (text) => until(`"${text}" in the status bar, not "${ui.status()}"`, () => ui.status() === text);
const calls = () => fs.readFileSync(path.join(dir, 'calls'), 'utf8').trim().split('\n');
const wrong = (more = {}) => ({ file: path.join(dir, 'main.cpp'), line: 2, column: 10, message: "'nope' was not declared", ...more });

test('the status bar follows the program', async () => {
  begin();
  await until('hcc watch', () => fs.existsSync(path.join(dir, 'calls')) && calls()[0]);
  assert.equal(calls()[0], `watch ${dir}`);
  assert.equal(ui.status(), '');
  assert.ok(!ui.bars['hotcraft.restart'].visible);

  send(status());
  await says('watching');
  assert.ok(ui.bars['hotcraft.restart'].visible);
  send({ event: 'compiling' });
  await says('compiling');
  send({ event: 'patched', functions: ['f()', 'g()'], message: 'patched f(), g() · 5ms', mark: '✓' });
  await says('patched 2 functions');
  assert.match(ui.log, /✓ patched f\(\), g\(\)/);
  assert.match(ui.bars['hotcraft.status'].tooltip, /\/x\/app\nhcc 7, program 8\npatched f\(\)/);
  send({ event: 'not_run', functions: ['g()'] });
  await says('patched 2 functions, 1 not run yet');
  send({ event: 'now_ran', functions: ['g()'] });
  await says('patched 2 functions');
  send({ event: 'patched', functions: ['g()'] });
  send({ event: 'still_running', functions: ['main'] });
  await says('old code still runs');
  send({ event: 'waiting_for_loop', functions: ['main'] });
  await says('patched 2 functions');
  send({ event: 'still_running', functions: ['main'] });
  await says('old code still runs');
  send({ event: 'moved', functions: ['main'] });
  await says('patched 2 functions');
  send({ event: 'still_using', functions: ['run'] });
  await says('old data is still used');
  send({ event: 'not_run', functions: ['g()'] });
  await says('old data is still used');
  send({ event: 'patched', functions: ['h()'], unsure: 'main.cpp is built with -O2' });
  await says('patched 3 functions, maybe without effect');
  send({ event: 'something_new', message: 'from a later version' });
  send({ event: 'waiting_for_frame' });
  await says('waiting for hotcraft_frame()');
  assert.match(ui.log, /from a later version/);

  send({ event: 'starting' });
  await says('waiting for the program to start');
  assert.match(ui.bars['hotcraft.status'].tooltip, /program not running/);
  send({ event: 'compiling' });
  send({ event: 'restarting', reasons: ['the layout of $(x) changed', 'another'] });
  await says('restarting: the layout of $ (x) changed');
  send({ event: 'building' });
  send({ event: 'watching', pid: 9 });
  await says('restarted: the layout of $ (x) changed');
  assert.match(ui.bars['hotcraft.status'].tooltip, /program 9/);
  send({ event: 'unchanged' });
  send({ event: 'compiling' });
  send({ event: 'unchanged' });
  await says('watching');

  send({ event: 'crashed', signal: 'bus error', message: 'the program crashed (bus error) in f()\nIt waits. The next save goes on from here' });
  send({ event: 'unchanged' });
  await says('crashed (bus error)');
  send({ event: 'continued', functions: ['f()'] });
  await says('watching');
  send({ event: 'crashed', signal: 'bus error' });
  send({ event: 'patched', functions: ['f()'], unsure: 'main.cpp is built with -O2' });
  send({ event: 'continued', functions: ['f()'] });
  await says('patched 1 function, maybe without effect');

  send({ event: 'crashed', signal: 'segmentation fault', message: 'the program crashed (segmentation fault). The next save starts it again' });
  send({ event: 'waiting' });
  await until('the end of the program', () => /not running/.test(ui.bars['hotcraft.status'].tooltip));
  await says('crashed (segmentation fault)');
  send({ event: 'exited', code: 0 });
  await says('');
  assert.ok(!ui.bars['hotcraft.restart'].visible);
  assert.equal(ui.messages.length, 0);
});

test('only a new initial value', async () => {
  begin();
  send(status());
  await says('watching');
  send({ event: 'compiling' });
  await says('compiling');
  send({ event: 'patched', functions: [], set: ['speed'], message: 'speed has its new initial value now · 5ms', mark: '✓' });
  await says('watching');
  assert.match(ui.bars['hotcraft.status'].tooltip, /speed has its new initial value now/);
  send({ event: 'patched', functions: ['f()'] });
  await says('patched 1 function');
  send({ event: 'patched', set: ['speed'] });
  await says('patched 1 function');
  send({ event: 'exited' });
  await says('');
});

test('events in pieces', async () => {
  begin();
  for (const b of Buffer.from(`${JSON.stringify({ hcc: 7, version: 1, ...status() })}\n${JSON.stringify({ hcc: 7, version: 1, event: 'error', message: 'größer als 中' })}\n`)) {
    fs.appendFileSync(path.join(dir, 'events'), Buffer.of(b));
    await new Promise((r) => setTimeout(r, 1));
  }
  await says('größer als 中');
});

test('events of another version', async () => {
  begin();
  send(status());
  await says('watching');
  send({ event: 'patched', version: 2, functions: 3, message: 'patched' });
  await until('the log', () => /version 2/.test(ui.log));
  assert.equal(ui.status(), 'watching');
  send({ event: 'exited' });
  await says('unknown events, update the extension');
});

test('mistakes are shown in the editor until they are gone', async () => {
  begin();
  send(status());
  const other = { file: path.join(dir, 'other.cpp'), line: 5, column: 0, message: 'hm' };
  send({
    event: 'compile_error',
    message: 'compile error',
    errors: [wrong({ notes: [wrong({ line: 1, column: 1, message: 'declared here' })] }), wrong({ line: 3, column: 19, message: 'wrong' }), wrong({ line: 3, column: 0 })],
    warnings: [other],
  });
  await says('3 errors');
  assert.equal(ui.messages.length, 0);
  const [first, second, whole] = ui.problems.get(path.join(dir, 'main.cpp'));
  assert.deepEqual([first.range.start, first.range.end].map((p) => ({ ...p })), [{ line: 1, character: 9 }, { line: 1, character: 13 }]);
  assert.equal(first.message, "'nope' was not declared");
  assert.equal(first.source, 'hcc');
  assert.equal(first.severity, 0);
  assert.equal(first.relatedInformation[0].message, 'declared here');
  assert.deepEqual([second.range.start.character, second.range.end.character], [13, 18]);
  assert.deepEqual([whole.range.start.character, whole.range.end.character], [2, 21]);
  assert.equal(ui.problems.get(other.file)[0].severity, 1);

  send({ event: 'patched', functions: ['f()'], errors: [wrong()] });
  await says('1 error');
  assert.equal(ui.problems.size, 1);
  send({ event: 'unchanged' });
  await says('patched 1 function');
  assert.equal(ui.problems.size, 0);

  send({ event: 'compile_error', errors: [], message: 'c++: not found' });
  await says("doesn't compile");
});

test('what was there before', async () => {
  begin();
  send(status({ errors: [wrong()], patched: [{ name: 'f()' }], last: { event: 'compile_error', message: 'compile error' } }));
  await says('1 error');
  assert.equal(ui.problems.size, 1);
  send({ event: 'exited' });
  await says('');
  assert.equal(ui.problems.size, 0);

  send(status({ last: { event: 'refused', reasons: ['why'] } }));
  await says('not patched: why');
  send(status({ state: 'waiting', pid: undefined, last: { event: 'crashed', signal: 'aborted' } }));
  await says('crashed (aborted)');
  send(status({ state: 'crashed', last: { event: 'unchanged' } }));
  await says('crashed');
  send(status({ state: 'building', last: { event: 'building' } }));
  await says('building');
  send(status({ patched: [{ name: 'f()' }], last: { event: 'patched', functions: ['f()'] } }));
  await says('patched 1 function');
});

test('a refusal or a failed build is not a mistake in the code', async () => {
  begin();
  send(status());
  send({ event: 'refused', reasons: ['the layout of Pair changed'], message: 'not patched' });
  await says('not patched: the layout of Pair changed');
  send({ event: 'compiling' });
  send({ event: 'restarting', reasons: ['the layout of Pair changed'] });
  send({ event: 'building' });
  send({ event: 'error', message: 'the build failed (exit status 2); the program goes on\nlong output' });
  await says('the build failed (exit status 2); the program goes on');
  assert.equal(ui.problems.size, 0);
  assert.equal(ui.messages.length, 0);
});

test('what is patched, and restart', async () => {
  begin();
  send(status());
  await says('watching');
  fs.writeFileSync(path.join(dir, 'status.json'), '{"hcc":7}\n');
  await ui.run('patched');
  assert.match(ui.messages.pop().text, /nothing is patched/);

  fs.writeFileSync(path.join(dir, 'status.json'), JSON.stringify({ patched: [{ name: 'f()', file: path.join(dir, 'main.cpp'), line: 3 }, { name: 'g()' }] }));
  await ui.run('patched');
  assert.deepEqual(ui.picks.pop().map((i) => [i.label, i.description]), [['f()', 'main.cpp:3'], ['g()', undefined]]);
  assert.deepEqual(ui.shown.pop(), { file: path.join(dir, 'main.cpp'), line: 2 });
  assert.equal(calls().pop(), 'status -json -pid 7');

  await ui.run('restart');
  assert.equal(calls().pop(), 'restart -pid 7');
  assert.equal(ui.messages.length, 0);
  fs.writeFileSync(path.join(dir, 'broken'), '');
  await ui.run('restart');
  assert.equal(ui.messages.pop().text, 'hotcraft: the build failed (exit status 1); the program goes on');

  send({ ...status(), hcc: 17 });
  await until('the second program', () => ui.bars['hotcraft.status'].tooltip.includes('hcc 17'));
  fs.rmSync(path.join(dir, 'broken'));
  await ui.run('restart');
  assert.equal(ui.picks.pop().length, 2);
});

test('several programs of one hcc', async () => {
  begin();
  send({ ...status({ name: 'server' }), program: 'server' });
  send({ ...status({ name: 'client', pid: 9 }), program: 'client' });
  await until('the client', () => /program 9/.test(ui.bars['hotcraft.status'].tooltip));
  send({ event: 'patched', program: 'server', functions: ['f()'] });
  await says('patched 1 function');
  await ui.run('restart');
  assert.equal(ui.picks.pop().length, 2);
  assert.equal(calls().pop(), 'restart -pid 8');
  send({ event: 'exited', program: 'server' });
  await says('watching');
  await ui.run('restart');
  assert.equal(calls().pop(), 'restart -pid 9');
});

test('hcc attach can\'t restart a program', async () => {
  begin();
  send(status());
  await until('the button', () => ui.bars['hotcraft.restart'].visible);
  send({ ...status({ attached: true }), hcc: 17 });
  await until('no button', () => !ui.bars['hotcraft.restart'].visible);
  assert.match(ui.bars['hotcraft.status'].tooltip, /hcc 17, program 8\nhcc didn't start it/);
  send({ event: 'unchanged' });
  await until('the button for the other', () => ui.bars['hotcraft.restart'].visible);
  send({ event: 'exited' });
  await until('no button', () => !ui.bars['hotcraft.restart'].visible);
  fs.writeFileSync(path.join(dir, 'hcc'), "#!/bin/sh\necho \"hcc ✗ hcc didn't start this program, so it can't restart it\" >&2; exit 1\n");
  await ui.run('restart');
  assert.equal(ui.messages.pop().text, "hotcraft: hcc didn't start this program, so it can't restart it");
  send({ hcc: 17, event: 'ran', ran: [{ name: 'f()', count: 2 }], idle: 3 });
  send({ hcc: 17, event: 'refused', reasons: ['low.S is assembly'] });
  await says('not patched: low.S is assembly');
});

test('saves that wait', async () => {
  begin();
  send(status());
  await says('watching');
  assert.ok(!ui.bars['hotcraft.patch'].visible);
  await ui.run('pause');
  assert.equal(calls().pop(), 'pause -pid 7');
  send({ event: 'paused' });
  await says('watching · paused');
  assert.ok(ui.bars['hotcraft.patch'].visible);
  send({ event: 'saved', files: ['/x/a.c'] });
  await says('watching · paused, 1 file changed');
  send({ event: 'saved', files: ['/x/a.c', '/x/b.c', '/x/c.c'] });
  await says('watching · paused, 3 files changed');

  fs.writeFileSync(path.join(dir, 'broken'), '');
  await ui.run('patch');
  assert.equal(calls().pop(), 'patch -pid 7');
  assert.equal(ui.messages.length, 0);
  send({ event: 'compile_error', errors: [wrong()], message: 'compile error' });
  send({ event: 'saved' });
  await says('1 error · paused');
  await ui.run('resume');
  assert.equal(calls().pop(), 'resume -pid 7');
  send({ event: 'resumed' });
  await says('1 error');
  assert.ok(!ui.bars['hotcraft.patch'].visible);

  send(status({ paused: true, changed: ['/x/a.c'], patched: [{ name: 'f()' }] }));
  await says('patched 1 function · paused, 1 file changed');
});

test('start', async () => {
  begin();
  ui.answer = (text, actions) => actions[0];
  await ui.run('start');
  assert.match(ui.messages[0].text, /set hotcraft\.program/);
  assert.equal(ui.shown.pop(), 'workbench.action.openSettings');
  assert.deepEqual(ui.provider.provideTasks(), []);
  ui.extension.deactivate();
  fs.rmSync(dir, { recursive: true });

  begin({ program: 'build/app', args: ['a b', '--x'], build: 'make -C build', compileCommands: 'build', cwd: 'assets' });
  const [task] = ui.provider.provideTasks();
  assert.equal(task.name, 'run app');
  assert.deepEqual(task.execution.args, ['run', '-p', `${dir}/build`, '-build', 'make -C build', '--', `${dir}/build/app`, 'a b', '--x']);
  assert.equal(task.execution.options.cwd, `${dir}/assets`);
  assert.ok(task.isBackground);

  const definition = { type: 'hotcraft', program: '${workspaceFolder}/app' };
  const own = ui.provider.resolveTask({ definition, scope: ui.vscode.workspace.workspaceFolders[0], name: 'mine' });
  assert.equal(own.definition, definition);
  assert.deepEqual(own.execution.args, ['run', '--', '${workspaceFolder}/app']);
  assert.equal(ui.provider.resolveTask({ definition: { type: 'hotcraft' } }), undefined);
});

test('start with hotcraft.json', async () => {
  begin({ args: ['x'] });
  fs.writeFileSync(path.join(dir, 'hotcraft.json'), '{"program": "./app"}');
  await ui.run('start');
  assert.deepEqual(ui.messages, []);
  await until('hcc run', () => fs.existsSync(path.join(dir, 'calls')) && calls().includes('run'));
  assert.equal(ui.task.name, 'run hotcraft.json');
  assert.equal(ui.task.execution.options.cwd, dir);
  const [folder] = ui.vscode.workspace.workspaceFolders;
  assert.deepEqual(ui.provider.resolveTask({ definition: { type: 'hotcraft' }, scope: folder }).execution.args, ['run']);
});

test('a missing hcc is only mentioned in the log', async () => {
  begin();
  ui.extension.deactivate();
  ui = fake(dir, { hcc: path.join(dir, 'nothing') });
  ui.extension.activate({ subscriptions: [] });
  await until('the log', () => /isn't installed, or not in PATH/.test(ui.log));
  assert.equal(ui.messages.length, 0);
  await ui.run('restart');
  assert.match(ui.messages[0].text, /no program of this workspace runs/);
});

test('another hcc after a change of the setting', async () => {
  begin();
  send(status());
  await says('watching');
  fs.writeFileSync(path.join(dir, 'events'), '');
  ui.events.emit('configuration', { affectsConfiguration: (k) => k === 'hotcraft.hcc' });
  assert.equal(ui.status(), '');
  await until('the second watch', () => calls().filter((c) => c.startsWith('watch')).length === 2);
  send(status());
  await says('watching');
});

test('nothing from a workspace runs without trust', () => {
  begin();
  const { capabilities, contributes } = require('../package.json');
  assert.equal(capabilities.untrustedWorkspaces.supported, false);
  assert.equal(contributes.configuration.properties['hotcraft.hcc'].scope, 'machine');
});
