'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { test } = require('node:test');
const { fake, until } = require('./fake.js');
const { program } = require('./program.js');

for (const build of ['', 'sh build.sh']) {
  test(`with a real hcc ${build ? 'that builds' : ''}`, async (t) => {
    const p = program();
    const link = path.join(p.dir, 'link');
    fs.symlinkSync(p.work, link);
    const ui = fake(link, { hcc: p.hcc, program: 'app', build });
    ui.extension.activate({ subscriptions: [] });
    t.after(async () => {
      ui.extension.deactivate();
      for (const c of ui.tasks) {
        c.kill();
        await until('the end of hcc', () => c.exitCode !== null || c.signalCode !== null);
      }
      p.remove();
    });
    const says = (text) => until(`"${text}", not "${ui.status()}"\n${ui.log}`, () => ui.status() === text);
    const problems = () => ui.problems.get(path.join(link, 'main.c'));

    await ui.run('start');
    await says('watching');
    const { pid } = await until('the program', () => p.said().pid && p.said());

    p.edit('return 1;', 'return nothing;');
    await until('the mistake', problems);
    const [d] = problems();
    const at = 'nothing'.length;
    assert.deepEqual([d.severity, d.range.start.line, d.range.start.character, d.range.end.character], [0, 9, 8, 8 + at]);
    assert.match(d.message, /nothing/);
    await says('1 error');

    p.edit('return nothing;', 'return 2;');
    await says('patched 1 function');
    assert.equal(ui.problems.size, 0);
    await until('the new answer', () => p.said().answer === 2);
    assert.equal(p.said().pid, pid);

    await ui.run('patched');
    assert.deepEqual(ui.picks.pop().map((i) => [i.label, i.description]), [['answer', 'main.c:9']]);
    assert.deepEqual(ui.shown.pop(), { file: path.join(link, 'main.c'), line: 8 });

    await ui.run('pause');
    await says('patched 1 function · paused');
    p.edit('return 2;', 'return 3;');
    await says('patched 1 function · paused, 1 file changed');
    p.edit('return 3;', 'return 2;');
    await says('patched 1 function · paused');
    p.edit('return 2;', 'return 4;');
    await ui.run('patch');
    await until('the answer after the pause', () => p.said().answer === 4);
    await says('patched 1 function · paused');
    p.edit('return 4;', 'return 2;');
    await ui.run('resume');
    await until('the answer after hcc resume', () => p.said().answer === 2);
    await says('patched 1 function');

    await ui.run('restart');
    await says('restarted: you asked for it');
    const next = await until('the next program', () => p.said().pid !== pid && p.said());
    assert.equal(next.answer, 2);

    p.edit('int a, b;', 'int a, b, c;');
    if (build) {
      await says('restarted: the layout of Pair changed');
      await until('a restart', () => p.said().pid !== next.pid);
      p.edit('return 2;', 'return *(volatile int *)8;');
      await says('crashed (segmentation fault)');
    } else {
      await says('restart needed: the layout of Pair changed');
    }
    assert.equal(ui.messages.length, 0);

    ui.tasks[0].kill();
    await says('');
  });
}
