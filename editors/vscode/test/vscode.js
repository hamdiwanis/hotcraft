'use strict';

// Runs suite.js in a real VS Code: VSCODE is its executable.
const { spawnSync } = require('node:child_process');
const fs = require('node:fs');
const path = require('node:path');
const { program } = require('./program.js');

if (!process.env.VSCODE) {
  console.error('Set VSCODE to the VS Code executable, such as /usr/share/code/code');
  process.exit(2);
}
const p = program();
const user = path.join(p.dir, 'user');
fs.mkdirSync(path.join(user, 'User'), { recursive: true });
fs.writeFileSync(path.join(user, 'User/settings.json'), JSON.stringify({ 'hotcraft.hcc': p.hcc, 'telemetry.telemetryLevel': 'off', 'update.mode': 'none', 'workbench.startupEditor': 'none' }));
fs.mkdirSync(path.join(p.work, '.vscode'));
fs.writeFileSync(path.join(p.work, '.vscode/settings.json'), JSON.stringify({ 'hotcraft.program': 'app' }));
fs.writeFileSync(
  path.join(p.work, '.vscode/tasks.json'),
  JSON.stringify({ version: '2.0.0', tasks: [{ type: 'hotcraft', label: 'own', program: '${workspaceFolder}/app', build: 'sh build.sh' }] }),
);
const args = [
  p.work,
  `--extensionDevelopmentPath=${path.dirname(__dirname)}`,
  `--extensionTestsPath=${path.join(__dirname, 'suite.js')}`,
  `--user-data-dir=${user}`,
  `--extensions-dir=${path.join(p.dir, 'extensions')}`,
  '--disable-workspace-trust',
  '--disable-gpu',
  '--skip-welcome',
];
if (process.getuid && process.getuid() === 0) args.push('--no-sandbox');
const { status } = spawnSync(process.env.VSCODE, args, { stdio: 'inherit', timeout: 600000, env: { ...process.env, HOTCRAFT_WORK: p.work } });
p.remove();
process.exit(status ?? 1);
