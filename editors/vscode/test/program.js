'use strict';

// Builds hcc and a small program to edit, in a new folder. It is also the
// temporary folder, so that no other hcc on this machine is seen.
const { execFileSync } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const tmp = os.tmpdir();

const source = `#include <stdio.h>
#include <unistd.h>

struct Pair {
	int a, b;
};
struct Pair pair = {1, 2};

int answer(void) {
	return 1;
}

int main(void) {
	for (;;) {
		FILE *f = fopen("saying", "w");
		fprintf(f, "%d %d\\n", (int)getpid(), answer());
		fclose(f);
		rename("saying", "said");
		usleep(10000);
	}
}
`;

function program() {
  // On macOS, the usual folder leaves little room for the path of a socket.
  const dir = fs.realpathSync(fs.mkdtempSync(path.join(process.platform === 'darwin' ? '/tmp' : tmp, 'hc-')));
  const hcc = path.join(dir, 'hcc');
  execFileSync('go', ['build', '-o', hcc, './cmd/hcc'], { cwd: path.join(__dirname, '../../..'), stdio: 'inherit' });
  process.env.TMPDIR = dir;
  const work = path.join(dir, 'work');
  fs.mkdirSync(work);
  const file = path.join(work, 'main.c');
  fs.writeFileSync(file, source);
  const cc = process.env.CC || 'cc';
  const compile = [cc, '-g', '-O0', '-c', 'main.c', '-o', 'main.o'];
  fs.writeFileSync(path.join(work, 'compile_commands.json'), JSON.stringify([{ directory: work, file, arguments: compile }]));
  fs.writeFileSync(path.join(work, 'build.sh'), `${compile.join(' ')} && ${cc} -g -o app main.o\n`);
  execFileSync('sh', ['build.sh'], { cwd: work });
  return {
    dir,
    work,
    hcc,
    file,
    edit(from, to) {
      const text = fs.readFileSync(file, 'utf8');
      if (!text.includes(from)) throw new Error(`no ${from} in the source`);
      fs.writeFileSync(file, text.replace(from, to));
    },
    said() {
      try {
        const [pid, answer] = fs.readFileSync(path.join(work, 'said'), 'utf8').trim().split(' ');
        return { pid: Number(pid), answer: Number(answer) };
      } catch {
        return {};
      }
    },
    remove() {
      process.env.TMPDIR = tmp;
      fs.rmSync(dir, { recursive: true, force: true });
    },
  };
}

module.exports = { program };
