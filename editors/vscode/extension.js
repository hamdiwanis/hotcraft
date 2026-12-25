'use strict';

const vscode = require('vscode');
const { execFile, spawn } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const readline = require('node:readline');

let log, bar, restartButton, problems;
let child, timer, stopped, reported;
let sessions = new Map(); // by the process id of hcc
let current; // the session that did something last

function activate(context) {
  log = vscode.window.createOutputChannel('hotcraft');
  problems = vscode.languages.createDiagnosticCollection('hotcraft');
  bar = vscode.window.createStatusBarItem('hotcraft.status', vscode.StatusBarAlignment.Left, 10);
  bar.name = 'hotcraft';
  bar.command = 'hotcraft.patched';
  restartButton = vscode.window.createStatusBarItem('hotcraft.restart', vscode.StatusBarAlignment.Left, 9);
  restartButton.name = 'hotcraft: Restart';
  restartButton.text = '$(debug-restart)';
  restartButton.tooltip = 'Restart the program that hcc runs';
  restartButton.command = 'hotcraft.restart';
  context.subscriptions.push(
    log, problems, bar, restartButton,
    vscode.commands.registerCommand('hotcraft.start', start),
    vscode.commands.registerCommand('hotcraft.restart', restart),
    vscode.commands.registerCommand('hotcraft.patched', showPatched),
    vscode.commands.registerCommand('hotcraft.log', () => log.show()),
    vscode.tasks.registerTaskProvider('hotcraft', { provideTasks: settingsTasks, resolveTask }),
    vscode.workspace.onDidChangeWorkspaceFolders(watchAgain),
    vscode.workspace.onDidChangeConfiguration((e) => e.affectsConfiguration('hotcraft.hcc') && watchAgain()),
  );
  stopped = false;
  watch();
}

function deactivate() {
  stopped = true;
  clearTimeout(timer);
  if (child) child.kill();
}

const command = () => vscode.workspace.getConfiguration('hotcraft').get('hcc') || 'hcc';

const folders = () => (vscode.workspace.workspaceFolders || []).filter((f) => f.uri.scheme === 'file');

function watch() {
  const began = Date.now();
  const mine = spawn(command(), ['watch', ...folders().map((f) => f.uri.fsPath)], { cwd: os.homedir(), stdio: ['ignore', 'pipe', 'pipe'] });
  child = mine;
  let complaint = '';
  let over = false;
  const end = (why) => {
    if (over) return;
    over = true;
    if (child !== mine || stopped) return;
    child = undefined;
    sessions.clear();
    show();
    if (why !== reported) log.appendLine(`hcc watch ended: ${why}`);
    reported = why;
    timer = setTimeout(watch, Date.now() - began > 10000 ? 1000 : 30000);
  };
  mine.stderr.on('data', (b) => (complaint = (complaint + b).slice(0, 500)));
  mine.on('error', (e) => end(e.code === 'ENOENT' ? `${command()} isn't installed, or not in PATH. The setting hotcraft.hcc can have its full path` : e.message));
  mine.on('close', (code) => end(complaint.trim().split('\n')[0] || `exit status ${code}`));
  readline.createInterface({ input: mine.stdout }).on('line', (line) => {
    if (child !== mine) return;
    let event;
    try {
      event = JSON.parse(line);
    } catch {
      return log.appendLine(line);
    }
    handle(event);
  });
}

function watchAgain() {
  clearTimeout(timer);
  const old = child;
  child = undefined;
  if (old) old.kill();
  sessions.clear();
  show();
  watch();
}

// handle brings the state up to date with an event of docs/protocol.md.
function handle(e) {
  if (e.text) log.appendLine(`${e.mark || '·'} ${e.text.replaceAll('\n', '\n  ')}`);
  let s = sessions.get(e.hcc);
  const before = s && s.phase;
  if (e.event === 'attached') {
    const { state, last } = e.status;
    s = { hcc: e.hcc, status: e.status, patched: new Set((e.status.patched || []).map((f) => f.name)), diagnostics: e.status.diagnostics || [] };
    s.phase = { building: 'building', waiting: 'crashed' }[state] || (last && ['error', 'refused', 'still-running'].includes(last.event) ? last.event : 'running');
    s.text = last && last.text;
    sessions.set(e.hcc, s);
  }
  if (!s) return;
  switch (e.event) {
    case 'attached':
      break;
    case 'message':
      return;
    case 'compiling':
    case 'building':
      s.phase = e.event;
      break;
    case 'patched':
      e.functions.forEach((f) => s.patched.add(f));
      s.phase = e.warning ? 'unsure' : 'running';
      break;
    case 'unchanged':
      s.phase = 'running';
      break;
    case 'error':
      s.phase = before === 'building' ? 'broken' : 'error';
      if (s.phase === 'broken') notify(vscode.window.showErrorMessage, e.text);
      break;
    case 'refused':
      s.phase = 'refused';
      if (!s.status.build) {
        const why = (e.reasons || []).join('; ');
        notify(vscode.window.showWarningMessage, `not patched: ${why}. Build the program, then restart it.`, 'Restart');
      }
      break;
    case 'still-running':
      s.phase = 'still-running';
      break;
    case 'crashed':
      s.phase = 'crashed';
      notify(vscode.window.showErrorMessage, e.text);
      break;
    case 'restarted':
      s.patched.clear();
      s.status.pid = e.pid;
      s.phase = 'running';
      break;
    case 'ended':
      sessions.delete(e.hcc);
      break;
    default:
      return;
  }
  if (['patched', 'unchanged', 'refused', 'error', 'restarted'].includes(e.event)) s.diagnostics = e.diagnostics || [];
  if (e.text) s.text = e.text;
  current = e.hcc;
  show();
}

async function notify(how, text, action = 'Show Log') {
  const chosen = await how(`hotcraft: ${text.split('\n')[0]}`, action);
  if (chosen === 'Show Log') log.show();
  if (chosen === 'Restart') restart();
}

function show() {
  showProblems();
  const s = sessions.get(current) || [...sessions.values()].pop();
  if (!s) {
    bar.hide();
    restartButton.hide();
    return;
  }
  const errors = s.diagnostics.filter((d) => d.severity === 'error').length;
  const count = (n, what) => `${n} ${what}${n === 1 ? '' : 's'}`;
  let [icon, text, colour] = {
    compiling: ['sync~spin', 'compiling'],
    building: ['sync~spin', 'building'],
    broken: ['error', 'the build failed', 'error'],
    error: ['error', errors ? count(errors, 'error') : "doesn't compile", 'error'],
    crashed: ['error', 'crashed', 'error'],
    refused: ['warning', s.status.build ? 'restarting' : 'restart needed', 'warning'],
    'still-running': ['warning', 'old code still runs', 'warning'],
    unsure: ['warning', `patched ${count(s.patched.size, 'function')}, maybe without effect`, 'warning'],
    running: ['flame', s.patched.size ? `patched ${count(s.patched.size, 'function')}` : 'watching'],
  }[s.phase];
  if (errors && s.phase === 'running') [icon, text, colour] = ['error', count(errors, 'error'), 'error'];
  bar.text = `$(${icon}) hcc: ${text}`;
  bar.backgroundColor = colour && new vscode.ThemeColor(`statusBarItem.${colour}Background`);
  bar.tooltip = [...sessions.values()].map(describe).join('\n\n');
  bar.show();
  restartButton.show();
}

function describe(s) {
  const lines = [[s.status.program, ...(s.status.args || [])].join(' '), `hcc ${s.hcc}, program ${s.status.pid || 'not running'}`];
  if (s.text) lines.push(s.text.split('\n').slice(0, 8).join('\n'));
  return lines.join('\n');
}

function showProblems() {
  const files = new Map();
  for (const s of sessions.values()) {
    let last;
    for (const d of s.diagnostics) {
      const file = local(d.file);
      const range = rangeOf(file, d);
      if (d.severity === 'note' && last) {
        const more = new vscode.DiagnosticRelatedInformation(new vscode.Location(vscode.Uri.file(file), range), d.message);
        last.relatedInformation = [...(last.relatedInformation || []), more];
        continue;
      }
      const severity = { error: 'Error', warning: 'Warning', note: 'Information' }[d.severity];
      last = new vscode.Diagnostic(range, d.message, vscode.DiagnosticSeverity[severity]);
      last.source = 'hcc';
      files.set(file, [...(files.get(file) || []), last]);
    }
  }
  problems.clear();
  for (const [file, list] of files) problems.set(vscode.Uri.file(file), list);
}

// local names a file as the editor does, if the workspace was opened through a
// symbolic link.
function local(file) {
  for (const f of folders()) {
    try {
      const real = fs.realpathSync(f.uri.fsPath);
      if (real !== f.uri.fsPath && file.startsWith(real + path.sep)) return path.join(f.uri.fsPath, file.slice(real.length));
    } catch {}
  }
  return file;
}

// rangeOf covers the word at a diagnostic's place, or the line's text if the
// column isn't known.
function rangeOf(file, d) {
  const n = d.line - 1;
  let text = '';
  try {
    text = fs.readFileSync(file, 'utf8').split(/\r?\n/)[n] || '';
  } catch {}
  if (!d.column) return new vscode.Range(n, text.length - text.trimStart().length, n, text.trimEnd().length);
  const from = Buffer.from(text).subarray(0, d.column - 1).toString().length;
  const word = /^\w+/.exec(text.slice(from));
  return new vscode.Range(n, from, n, from + (word ? word[0].length : 1));
}

// hcc runs a client command and returns what it prints.
function hcc(...args) {
  return new Promise((resolve, reject) => {
    execFile(command(), args, { cwd: os.homedir(), maxBuffer: 1 << 26 }, (err, stdout, stderr) => {
      if (err) reject(new Error(stderr.replace(/^hcc ✗ /, '').trim() || err.message));
      else resolve(stdout);
    });
  });
}

async function choose() {
  if (sessions.size === 0) {
    const chosen = await vscode.window.showInformationMessage('hotcraft: no program of this workspace runs under hcc.', 'Start');
    if (chosen) start();
    return undefined;
  }
  if (sessions.size === 1) return [...sessions.values()][0];
  const items = [...sessions.values()].map((s) => ({ label: path.basename(s.status.program), description: (s.status.args || []).join(' '), detail: `program ${s.status.pid || 'not running'}`, session: s }));
  const chosen = await vscode.window.showQuickPick(items, { placeHolder: 'Which program?' });
  return chosen && chosen.session;
}

async function restart() {
  const s = await choose();
  if (!s) return;
  try {
    await vscode.window.withProgress({ location: vscode.ProgressLocation.Window, title: 'hotcraft: restarting' }, () => hcc('restart', '-pid', String(s.hcc)));
  } catch (e) {
    notify(vscode.window.showErrorMessage, e.message);
  }
}

async function showPatched() {
  const s = await choose();
  if (!s) return;
  let patched;
  try {
    patched = JSON.parse(await hcc('status', '-json', '-pid', String(s.hcc))).patched || [];
  } catch (e) {
    return notify(vscode.window.showErrorMessage, e.message);
  }
  if (patched.length === 0) {
    return vscode.window.showInformationMessage('hotcraft: nothing is patched since the program started.');
  }
  const items = patched.map((f) => ({ label: f.name, description: f.file && `${vscode.workspace.asRelativePath(local(f.file))}:${f.line}`, file: f.file, line: f.line }));
  const chosen = await vscode.window.showQuickPick(items, { placeHolder: 'Functions patched since the program started', matchOnDescription: true });
  if (chosen && chosen.file) {
    const at = new vscode.Position(chosen.line - 1, 0);
    await vscode.window.showTextDocument(vscode.Uri.file(local(chosen.file)), { selection: new vscode.Range(at, at) });
  }
}

async function start() {
  const tasks = settingsTasks();
  if (tasks.length === 0) {
    const chosen = await vscode.window.showInformationMessage('hotcraft: set hotcraft.program to the program to run.', 'Open Settings');
    if (chosen) vscode.commands.executeCommand('workbench.action.openSettings', 'hotcraft');
    return;
  }
  let task = tasks[0];
  if (tasks.length > 1) {
    const chosen = await vscode.window.showQuickPick(tasks.map((t) => ({ label: t.name, description: t.scope.name, task: t })), { placeHolder: 'Which program?' });
    if (!chosen) return;
    task = chosen.task;
  }
  await vscode.tasks.executeTask(task);
}

function settingsTasks() {
  const tasks = [];
  for (const folder of folders()) {
    const config = vscode.workspace.getConfiguration('hotcraft', folder.uri);
    if (!config.get('program')) continue;
    const definition = { type: 'hotcraft' };
    for (const key of ['program', 'args', 'build', 'compileCommands', 'cwd']) {
      const v = config.get(key);
      if (v && v.length) definition[key] = v;
    }
    tasks.push(makeTask(definition, folder, `run ${path.basename(definition.program)}`));
  }
  return tasks;
}

function resolveTask(task) {
  return task.definition.program ? makeTask(task.definition, task.scope, task.name) : undefined;
}

function makeTask(definition, scope, name) {
  const root = scope && scope.uri ? scope.uri.fsPath : (folders()[0] || { uri: { fsPath: os.homedir() } }).uri.fsPath;
  const from = (p) => (p.startsWith('${') ? p : path.resolve(root, p));
  const args = ['run'];
  if (definition.compileCommands) args.push('-p', from(definition.compileCommands));
  if (definition.build) args.push('-build', definition.build);
  args.push('--', from(definition.program), ...(definition.args || []));
  const run = new vscode.ProcessExecution(command(), args, { cwd: definition.cwd ? from(definition.cwd) : root });
  const task = new vscode.Task(definition, scope, name, 'hotcraft', run, []);
  task.isBackground = true;
  task.presentationOptions = { reveal: vscode.TaskRevealKind.Always, panel: vscode.TaskPanelKind.Dedicated, focus: false };
  return task;
}

module.exports = { activate, deactivate };
