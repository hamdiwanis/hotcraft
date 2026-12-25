'use strict';

// A stand-in for the vscode module that remembers what the extension shows.
const { spawn } = require('node:child_process');
const { EventEmitter } = require('node:events');
const Module = require('node:module');
const path = require('node:path');

class Position {
  constructor(line, character) {
    Object.assign(this, { line, character });
  }
}

class Range {
  constructor(a, b, c, d) {
    [this.start, this.end] = typeof a === 'number' ? [new Position(a, b), new Position(c, d)] : [a, b];
  }
}

const Uri = { file: (p) => ({ scheme: 'file', fsPath: p, toString: () => `file://${p}` }) };

const make = (...names) => class {
  constructor(...args) {
    names.forEach((n, i) => (this[n] = args[i]));
  }
};

function fake(folder, settings) {
  const events = new EventEmitter();
  const ui = { bars: {}, problems: new Map(), messages: [], picks: [], shown: [], tasks: [], log: '', answer: () => undefined, events };
  const message = (kind) => async (text, ...actions) => {
    ui.messages.push({ kind, text, actions });
    return ui.answer(text, actions);
  };
  const commands = {};
  const vscode = {
    Position,
    Range,
    Uri,
    ThemeColor: make('id'),
    Diagnostic: make('range', 'message', 'severity'),
    DiagnosticRelatedInformation: make('location', 'message'),
    Location: make('uri', 'range'),
    Task: make('definition', 'scope', 'name', 'source', 'execution', 'problemMatchers'),
    ProcessExecution: make('process', 'args', 'options'),
    DiagnosticSeverity: { Error: 0, Warning: 1, Information: 2 },
    StatusBarAlignment: { Left: 1 },
    ProgressLocation: { Window: 10 },
    TaskRevealKind: { Always: 1 },
    TaskPanelKind: { Dedicated: 2 },
    window: {
      createOutputChannel: () => ({ appendLine: (l) => (ui.log += l + '\n'), show: () => ui.shown.push('log'), dispose() {} }),
      createStatusBarItem: (id) => (ui.bars[id] = { visible: false, show() { this.visible = true; }, hide() { this.visible = false; }, dispose() {} }),
      showErrorMessage: message('error'),
      showWarningMessage: message('warning'),
      showInformationMessage: message('info'),
      showQuickPick: async (items) => {
        ui.picks.push(items);
        return items[0];
      },
      showTextDocument: async (uri, options) => ui.shown.push({ file: uri.fsPath, line: options.selection.start.line }),
      withProgress: (options, f) => f(),
    },
    languages: {
      createDiagnosticCollection: () => ({ clear: () => ui.problems.clear(), set: (uri, list) => ui.problems.set(uri.fsPath, list), dispose() {} }),
    },
    commands: {
      registerCommand: (name, f) => (commands[name] = f),
      executeCommand: async (name, ...args) => (commands[name] ? commands[name](...args) : ui.shown.push(name)),
    },
    tasks: {
      registerTaskProvider: (type, provider) => (ui.provider = provider),
      executeTask: async (task) => {
        const { process: exe, args, options } = task.execution;
        ui.tasks.push(spawn(exe, args, { cwd: options.cwd, stdio: ['ignore', 'pipe', 'pipe'] }));
        ui.task = task;
      },
    },
    workspace: {
      workspaceFolders: folder && [{ name: path.basename(folder), uri: Uri.file(folder) }],
      getConfiguration: () => ({ get: (key) => settings[key] }),
      asRelativePath: (p) => path.relative(folder, p),
      onDidChangeWorkspaceFolders: (f) => events.on('folders', f),
      onDidChangeConfiguration: (f) => events.on('configuration', f),
    },
  };
  ui.vscode = vscode;
  ui.run = (name) => vscode.commands.executeCommand(`hotcraft.${name}`);
  ui.status = () => (ui.bars['hotcraft.status'].visible ? ui.bars['hotcraft.status'].text.replace(/^\$\(.*?\) hcc: /, '') : '');

  const load = Module._load;
  Module._load = (name, ...rest) => (name === 'vscode' ? vscode : load(name, ...rest));
  const file = require.resolve('../extension.js');
  delete require.cache[file];
  ui.extension = require(file);
  Module._load = load;
  return ui;
}

async function until(what, f, seconds = parseInt(process.env.HOTCRAFT_WAIT, 10) || 30) {
  for (const end = Date.now() + seconds * 1000; Date.now() < end; ) {
    const v = await f();
    if (v) return v;
    await new Promise((r) => setTimeout(r, 20));
  }
  throw new Error(`timed out waiting for ${what}`);
}

module.exports = { fake, until };
