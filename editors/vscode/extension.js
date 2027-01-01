'use strict';

const vscode = require('vscode');
const { execFile, spawn } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const readline = require('node:readline');

let log, bar, restartButton, patchButton, problems;
let child, timer, stopped, reported;
let sessions = new Map(); // by key
let current; // the session that did something last
let foreign; // events of another version came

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
  patchButton = vscode.window.createStatusBarItem('hotcraft.patch', vscode.StatusBarAlignment.Left, 8);
  patchButton.name = 'hotcraft: Patch Now';
  patchButton.text = '$(zap)';
  patchButton.tooltip = 'Patch the program with everything that you saved';
  patchButton.command = 'hotcraft.patch';
  context.subscriptions.push(
    log, problems, bar, restartButton, patchButton,
    vscode.commands.registerCommand('hotcraft.start', start),
    vscode.commands.registerCommand('hotcraft.restart', restart),
    vscode.commands.registerCommand('hotcraft.patch', patch),
    vscode.commands.registerCommand('hotcraft.pause', () => order('pause')),
    vscode.commands.registerCommand('hotcraft.resume', () => order('resume')),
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
    forget();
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
  forget();
  watch();
}

function forget() {
  sessions.clear();
  foreign = false;
  show();
}

const SHOWN = ['compile_error', 'error', 'refused', 'crashed', 'still_running', 'still_using', 'not_run', 'waiting_for_frame'];

// An hcc can run several programs, which have names then.
const key = (e) => (e.program ? `${e.hcc} ${e.program}` : String(e.hcc));

const pid = (s) => String((s.status.name && s.status.pid) || s.hcc);

// handle brings the state up to date with an event of docs/protocol.md.
function handle(e) {
  if (e.message) log.appendLine(`${e.mark || '·'} ${e.message.replaceAll('\n', '\n  ')}`);
  if (e.version !== 1) {
    if (!foreign) log.appendLine(`This hcc writes events of version ${e.version}, which the extension doesn't know. Update the extension.`);
    foreign = true;
    return show();
  }
  let s = sessions.get(key(e));
  if (e.event === 'attached') {
    const { state, last } = e.status;
    s = { hcc: e.hcc, status: e.status, patched: new Set((e.status.patched || []).map((f) => f.name)), phase: 'watching' };
    sessions.set(key(e), s);
    if (last && SHOWN.includes(last.event)) enter(s, last);
    if (state === 'building' || state === 'starting') s.phase = state;
    s.waits = state === 'crashed';
    if (e.status.paused) s.saved = e.status.changed || [];
    Object.assign(s, { errors: e.status.errors || [], warnings: e.status.warnings || [] });
  } else if (!s) {
    return;
  } else if (e.event === 'exited') {
    sessions.delete(key(e));
  } else if (!enter(s, e)) {
    return;
  }
  current = key(e);
  show();
}

// enter changes the state of a session, and reports whether the event did.
function enter(s, e) {
  switch (e.event) {
    case 'compiling':
      s.reasons = undefined;
      break;
    case 'building':
      if (s.phase === 'restarting') return false; // the reasons matter more
      break;
    case 'patched':
      (e.functions || []).forEach((f) => s.patched.add(f));
      break;
    case 'restarting':
    case 'refused':
      s.reasons = e.reasons;
      break;
    case 'watching':
      s.waits = false;
      s.patched.clear();
      s.status.pid = e.pid;
      break;
    case 'crashed':
      s.waits = true;
      s.signal = e.signal;
      break;
    case 'continued':
      s.waits = false;
      if (s.phase === 'crashed') break;
      return true;
    case 'waiting':
      s.waits = false;
      s.status.pid = undefined;
      return true;
    case 'paused':
    case 'saved':
      s.saved = e.files || [];
      return true;
    case 'resumed':
      s.saved = undefined;
      return true;
    case 'starting':
      s.waits = false;
      s.status.pid = undefined;
      break;
    case 'not_run':
      if (!['watching', 'patched', 'moved'].includes(s.phase)) return false; // something else matters more
      s.idle = e.functions.length;
      break;
    case 'now_ran':
      if (s.phase !== 'not_run') return false;
      s.phase = 'patched';
      return true;
    case 'unchanged':
    case 'compile_error':
    case 'error':
    case 'still_running':
    case 'still_using':
    case 'waiting_for_loop':
    case 'moved':
    case 'waiting_for_frame':
      break;
    default:
      return false;
  }
  s.phase = e.event;
  if (e.event !== 'not_run') s.unsure = e.unsure;
  if (e.message) s.message = e.message;
  if (['patched', 'unchanged', 'refused', 'restarting', 'compile_error', 'error', 'watching'].includes(e.event)) {
    s.errors = e.errors || [];
    s.warnings = e.warnings || [];
  }
  return true;
}

function show() {
  showProblems();
  const s = sessions.get(current) || [...sessions.values()].pop();
  const [icon, text, colour] = s ? status(s) : foreign ? ['question', 'unknown events, update the extension', 'warning'] : [];
  if (!icon) {
    bar.hide();
    restartButton.hide();
    patchButton.hide();
    return;
  }
  bar.text = `$(${icon}) hcc: ${short(text)}${s && s.saved ? paused(s.saved.length) : ''}`;
  bar.backgroundColor = colour && new vscode.ThemeColor(`statusBarItem.${colour}Background`);
  bar.tooltip = [...sessions.values()].map(describe).join('\n\n');
  bar.show();
  if (s && !s.status.attached) restartButton.show();
  else restartButton.hide();
  if (s && s.saved) patchButton.show();
  else patchButton.hide();
}

const paused = (n) => ` · paused${n > 0 ? `, ${count(n, 'file')} changed` : ''}`;

// short fits a text into the status bar, where $( would begin an icon.
function short(text) {
  text = text.split('\n')[0].replaceAll('$(', '$ (');
  return text.length > 80 ? `${text.slice(0, 79)}…` : text;
}

const count = (n, what) => `${n} ${what}${n === 1 ? '' : 's'}`;

function status(s) {
  const why = s.reasons && s.reasons.length > 0 ? `: ${s.reasons[0]}` : '';
  switch (s.phase) {
    case 'compiling':
    case 'building':
      return ['sync~spin', s.phase];
    case 'restarting':
      return ['sync~spin', `restarting${why}`, 'warning'];
    case 'refused':
      return ['warning', `not patched${why}`, 'warning'];
    case 'still_running':
      return ['warning', 'old code still runs', 'warning'];
    case 'still_using':
      return ['warning', 'old data is still used', 'warning'];
    case 'waiting_for_frame':
      return ['watch', 'waiting for hotcraft_frame()'];
    case 'starting':
      return ['watch', 'waiting for the program to start'];
    case 'crashed':
      return crashed(s);
    case 'error':
      return ['error', s.message || 'error', 'error'];
  }
  if (s.errors.length > 0) return ['error', count(s.errors.length, 'error'), 'error'];
  if (s.phase === 'compile_error') return ['error', "doesn't compile", 'error'];
  if (s.waits) return crashed(s);
  if (s.phase === 'watching' && why) return ['debug-restart', `restarted${why}`];
  if (s.unsure) return ['warning', `patched ${count(s.patched.size, 'function')}, maybe without effect`, 'warning'];
  if (s.phase === 'not_run') return ['flame', `patched ${count(s.patched.size, 'function')}, ${s.idle} not run yet`];
  return ['flame', s.patched.size > 0 ? `patched ${count(s.patched.size, 'function')}` : 'watching'];
}

const crashed = (s) => ['error', s.signal ? `crashed (${s.signal})` : 'crashed', 'error'];

function describe(s) {
  const lines = [[s.status.program, ...(s.status.args || [])].join(' '), `hcc ${s.hcc}, program ${s.status.pid || 'not running'}`];
  if (s.status.attached) lines.push("hcc didn't start it, so it can't restart it");
  if (s.message) lines.push(s.message.split('\n').slice(0, 8).join('\n'));
  return lines.join('\n');
}

function showProblems() {
  const files = new Map();
  for (const s of sessions.values()) {
    for (const [list, severity] of [[s.errors, 'Error'], [s.warnings, 'Warning']]) {
      for (const e of list) {
        const { uri, range } = locate(e);
        const d = new vscode.Diagnostic(range, e.message, vscode.DiagnosticSeverity[severity]);
        d.source = 'hcc';
        d.relatedInformation = (e.notes || []).map((n) => new vscode.DiagnosticRelatedInformation(locate(n), n.message));
        files.set(uri.fsPath, [...(files.get(uri.fsPath) || []), d]);
      }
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

// locate finds the word at a place, or the text of the line if the column isn't
// known. Columns are bytes there and UTF-16 units here.
function locate({ file, line, column }) {
  file = local(file);
  const n = Math.max(line - 1, 0);
  let text = '';
  try {
    text = fs.readFileSync(file, 'utf8').split(/\r?\n/)[n] || '';
  } catch {}
  let from = text.length - text.trimStart().length;
  let to = text.trimEnd().length;
  if (column) {
    from = Buffer.from(text).subarray(0, column - 1).toString().length;
    const word = /^(?:[\p{L}\p{N}_]+|.)/u.exec(text.slice(from));
    to = from + (word ? word[0].length : 1);
  }
  return new vscode.Location(vscode.Uri.file(file), new vscode.Range(n, from, n, to));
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

const restart = () => order('restart', 'restarting');

// What a patch led to comes with the events, also if it failed.
const patch = () => order('patch', 'patching', (e) => log.appendLine(e.message));

async function order(what, title = what, failed = complain) {
  const s = await choose();
  if (!s) return;
  try {
    await vscode.window.withProgress({ location: vscode.ProgressLocation.Window, title: `hotcraft: ${title}` }, () => hcc(what, '-pid', pid(s)));
  } catch (e) {
    failed(e);
  }
}

async function complain(e) {
  if (await vscode.window.showErrorMessage(`hotcraft: ${e.message.split('\n')[0]}`, 'Show Log')) log.show();
}

async function showPatched() {
  const s = await choose();
  if (!s) return;
  let patched;
  try {
    patched = JSON.parse(await hcc('status', '-json', '-pid', pid(s))).patched || [];
  } catch (e) {
    return complain(e);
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

// hcc run alone then knows the program.
const hasFile = (folder) => folder && folder.uri && fs.existsSync(path.join(folder.uri.fsPath, 'hotcraft.json'));

function settingsTasks() {
  const tasks = [];
  for (const folder of folders()) {
    const config = vscode.workspace.getConfiguration('hotcraft', folder.uri);
    if (!config.get('program') && !hasFile(folder)) continue;
    const definition = { type: 'hotcraft' };
    for (const key of ['program', 'args', 'build', 'compileCommands', 'cwd']) {
      const v = config.get(key);
      if (v && v.length) definition[key] = v;
    }
    tasks.push(makeTask(definition, folder, `run ${path.basename(definition.program || 'hotcraft.json')}`));
  }
  return tasks;
}

function resolveTask(task) {
  return task.definition.program || hasFile(task.scope) ? makeTask(task.definition, task.scope, task.name) : undefined;
}

function makeTask(definition, scope, name) {
  const root = scope && scope.uri ? scope.uri.fsPath : (folders()[0] || { uri: { fsPath: os.homedir() } }).uri.fsPath;
  const from = (p) => (p.startsWith('${') ? p : path.resolve(root, p));
  const args = ['run'];
  if (definition.compileCommands) args.push('-p', from(definition.compileCommands));
  if (definition.build) args.push('-build', definition.build);
  if (definition.program) args.push('--', from(definition.program), ...(definition.args || []));
  const run = new vscode.ProcessExecution(command(), args, { cwd: definition.cwd ? from(definition.cwd) : root });
  const task = new vscode.Task(definition, scope, name, 'hotcraft', run, []);
  task.isBackground = true;
  task.presentationOptions = { reveal: vscode.TaskRevealKind.Always, panel: vscode.TaskPanelKind.Dedicated, focus: false };
  return task;
}

module.exports = { activate, deactivate };
