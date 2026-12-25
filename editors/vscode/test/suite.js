'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vscode = require('vscode');
const { until } = require('./fake.js');

const work = process.env.HOTCRAFT_WORK;
const file = path.join(work, 'main.c');

function edit(from, to) {
  const text = fs.readFileSync(file, 'utf8');
  assert.ok(text.includes(from), from);
  fs.writeFileSync(file, text.replace(from, to));
}

function said() {
  try {
    return fs.readFileSync(path.join(work, 'said'), 'utf8').trim().split(' ').map(Number);
  } catch {
    return [];
  }
}

const problems = () => vscode.languages.getDiagnostics(vscode.Uri.file(file)).filter((d) => d.source === 'hcc');

exports.run = async () => {
  const editor = await vscode.window.showTextDocument(vscode.Uri.file(file));
  await vscode.commands.executeCommand('hotcraft.start');
  await until('the program', () => said().length === 2);
  const [pid] = said();

  edit('return 1;', 'return nothing;');
  await until('the mistake', () => problems().length === 1);
  const [d] = problems();
  assert.equal(d.severity, vscode.DiagnosticSeverity.Error);
  assert.equal(new vscode.Range(9, 8, 9, 15).isEqual(d.range), true, JSON.stringify(d.range));
  await until('the editor to read the file again', () => editor.document.getText(d.range) === 'nothing');

  edit('return nothing;', 'return 2;');
  await until('the patch', () => said()[1] === 2);
  await until('no more mistakes', () => problems().length === 0);
  assert.equal(said()[0], pid);
  const patched = vscode.commands.executeCommand('hotcraft.patched');
  await until('the function', async () => {
    await vscode.commands.executeCommand('workbench.action.acceptSelectedQuickOpenItem');
    return vscode.window.activeTextEditor?.selection.active.line === 8;
  });
  await patched;

  await vscode.commands.executeCommand('hotcraft.restart');
  await until('a restart', () => said()[0] !== pid && said()[1] === 1);
  edit('int a, b;', 'int a, b, c;');

  for (const e of vscode.tasks.taskExecutions) e.terminate();
  await until('the end', () => vscode.tasks.taskExecutions.length === 0);
  const own = (await vscode.tasks.fetchTasks()).find((t) => t.name === 'own');
  assert.ok(own, 'the task of tasks.json');
  const last = said()[0];
  await vscode.tasks.executeTask(own);
  await until('the program of the task', () => said()[0] !== last && said()[1] === 2);
  for (const e of vscode.tasks.taskExecutions) e.terminate();
  await until('the end', () => vscode.tasks.taskExecutions.length === 0);
};
