<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# For editors: talking to a running hcc

An editor needs these commands. The first two print JSON, one object per line, on
standard output, and the others print text for people. Mistakes go to standard error,
with exit status 1, or 2 if hcc doesn't understand the command line.

| Command | What it does |
|---|---|
| `hcc watch [DIR...]` | Prints what happens in every running hcc of this user, until it is stopped. |
| `hcc status -json [-pid N]` | Prints the status of each running hcc, or of one. |
| `hcc restart [-pid N]` | Restarts the program, and ends when it runs again. That fails for a program that hcc didn't start (`hcc attach`). |
| `hcc pause`, `hcc resume` | From then on, saves wait, or are patched again. Both take `-pid N` too. |
| `hcc patch [-pid N]` | Patches with everything that was saved, also while hcc is paused. It fails if that is refused or doesn't compile, and if the program crashes at once. |

Two more are for a program that waits after a crash. `hcc retry` runs the function
again without a save, and `hcc skip` leaves it.

`N` is the process id of hcc or of the program. If one hcc runs several programs,
`restart` and the commands below need that of a program. `hcc run`, `hcc test` and
`hcc attach` all count, but only root can reach one that runs with `sudo`.

The [VS Code extension](../editors/vscode) works this way.

## hcc watch

Start it once and keep it running. It finds each hcc by itself, also those that
start later. With folders, only programs count that are in one of them, or
are built from a file in one of them. It ends when the process that started it
ends.

Every line has `version` (1), `time` (UTC), `event`, and `hcc`, the process id of the
hcc that it is about:

```json
{"hcc":4711,"version":1,"time":"2026-12-25T09:30:00.120Z","event":"attached","status":{"version":1,"hcc":4711,"pid":4720,"program":"/src/build/app","state":"running","files":12}}
{"hcc":4711,"version":1,"time":"2026-12-25T09:30:20.031Z","event":"compiling","files":["/src/main.cpp"]}
{"hcc":4711,"version":1,"time":"2026-12-25T09:30:20.211Z","event":"compile_error","mark":"✗","message":"compile error\n...","files":["/src/main.cpp"],"errors":[{"file":"/src/main.cpp","line":26,"column":9,"message":"expected ';'"}],"duration_ms":180.4}
{"hcc":4711,"version":1,"time":"2026-12-25T09:30:31.877Z","event":"patched","mark":"✓","message":"patched label() · 210ms","files":["/src/main.cpp"],"functions":["label()"],"duration_ms":210.7}
{"hcc":4711,"version":1,"time":"2026-12-25T09:31:02.500Z","event":"exited","code":0}
```

| Event | When | Its own fields |
|---|---|---|
| `attached` | First, for each hcc. Again if `hcc watch` fell so far behind that events are missing: forget what you knew. | `status` |
| `compiling` | A save was seen. It comes again if another save follows before the result. | `files` |
| `patched` | The save is live. `functions` is empty if only initial values changed. | `functions`, `moved`, `added`, `set`, `kept`, `unsure`, `files`, `duration_ms`, `errors` |
| `unchanged` | The save compiled, and no function is different, or only those of a library that the program hasn't loaded. After `restarting`: the old code returned, so the program goes on. | `kept`, `unsure`, `files`, `duration_ms`, `errors` |
| `compile_error` | A save, the build or the [`generate`](settings.md) command has mistakes. The program goes on. | `errors`, `files`, `duration_ms` |
| `refused` | The save can't be patched in. It needs a restart, or something is missing or there twice. The program goes on. | `reasons`, `files`, `duration_ms`, `errors` |
| `restarting` | The same with `-build`, or a changed function doesn't return, or somebody asked for a restart. `building` follows if that needs a build, and then `watching`, `unchanged`, `compile_error`, `refused` or `error`. | `reasons`, `functions`, `files`, `duration_ms`, `errors` |
| `building` | The `-build` command runs. | |
| `starting` | A script or another command was started, and hcc waits until that starts the program (`-exe`). Also when the program ended and the script goes on. `watching` follows. | |
| `watching` | The program runs again. | `pid`, `duration_ms`, `errors` |
| `error` | Something else went wrong, such as the build. The program goes on. | `errors` |
| `waiting_for_frame` | The save waits until the program calls [`hotcraft_frame()`](hooks.md). Its result follows. | `files` |
| `still_running` | A second after a patch, these functions still run their old code. | `functions`, `reasons` |
| `still_using` | A second after a patch, something still uses the old copy of a constant that the patch changed. `functions` are those whose calls do, if it is known. | `functions` |
| `not_run` | A second after a patch, nothing has called these functions since. Maybe they only run at startup. It doesn't come once the program has used `fork`: the other process may have run them. Those of `still_running` and `waiting_for_loop` aren't in it. | `functions` |
| `now_ran` | All functions that `not_run` was about were called. | `functions` |
| `waiting_for_loop` | These go on in the new code when their loop begins again. `moved` follows. | `functions` |
| `moved` | They did. | `functions` |
| `crashed` | The program crashed. If a save did that at once, no `patched` may have come before. It waits for the fix, and `continued` follows. If it can't go on, `waiting` or `exited` follows. | `signal` |
| `continued` | The program goes on after a crash: this function runs again, or was left. | `functions` |
| `deoptimized`, `optimized` | A file runs without optimisation now, or with it again (`hcc deoptimize`, `hcc optimize`). | `functions`, `unsure`, `duration_ms` |
| `waiting` | No program runs. The next save tries again. | |
| `paused` | From now on, saves wait for `hcc patch`, and hcc doesn't restart the program by itself. | |
| `saved` | While it is paused, other files wait than before. After `hcc patch` or a restart, none do. | `files`: all that wait. Missing if none do |
| `resumed` | Every save is patched again. What waited comes next. | |
| `ran` | Somebody asked [what ran](#what-ran). | `ran`, `idle`, `unsure` |
| `warning`, `message` | Anything else that hcc says. | |
| `exited` | Last, for each hcc. After `hcc attach` the program may go on. | `code`, unless hcc was killed |

| Field | |
|---|---|
| `program` | Which program it is about, if hcc [runs several](processes.md). The name is `name` in its status. |
| `message`, `mark` | What hcc prints in its terminal, and the sign before it. |
| `errors`, `warnings` | All mistakes that stand after this event, also in files that this save didn't touch. If the fields are missing, there are none. Events without `errors` in the table say nothing about mistakes. |
| `functions` | Names, as a C++ programmer would write them. |
| `moved` | Functions whose running loop went on in the new code. |
| `added` | New functions and variables. |
| `set` | Variables that have their new initial value. |
| `kept` | Variables whose new initial value waits for a restart, or for a build if they are in a library. |
| `unsure` | Why a part of the save has no effect, such as a function that is removed but may still run, or a coroutine that goes on in its old code. In `ran`, why functions that ran may be missing. |
| `reasons` | Why the save can't be patched in, why the program restarts, or why a running loop keeps its old code. |
| `files` | Full paths of the saved files. |
| `duration_ms` | Milliseconds since the save was seen, or since the restart was asked for. |
| `pid` | The program's process id. |
| `code` | The exit status of hcc: that of the program, or 128 and the signal that ended it. |

Each of the `errors` and `warnings` has `file` (a full path), `line`, `column` and
`message`, and may have `notes` of the same form. Lines and columns start at 1. The
column counts bytes, whichever compiler it is from (gcc itself counts a tab as up to
8), and is 0 if the compiler gave none. Many editors count characters or UTF-16 units
instead. A mistake whose file hcc can't find is only in `message`.

This prints mistakes in the form that most editors can jump to, with
[jq](https://jqlang.org):

```sh
hcc watch | jq --unbuffered -r 'select(.event == "compile_error").errors[] | "\(.file):\(.line):\(.column): \(.message)"'
```

## Status

`hcc status -json` prints this for each hcc, and `attached` has it as `status`:

| Field | |
|---|---|
| `version` | 1, as in the events. |
| `hcc` | The process id of hcc. |
| `pid` | The program's process id. Missing if it isn't running. |
| `name` | What hcc calls the program, if it [runs several](processes.md). Each has a status of its own, with the same `hcc`. |
| `program`, `args`, `build` | What was started, and the `-build` command. `hcc test` has one of its own. There are no `args` if a script starts the program. |
| `attached` | `true` if hcc didn't start the program (`hcc attach`). It can't restart it then. |
| `state` | `running`, `stopped` (by a signal or a debugger; hcc goes on when the program does), `crashed` (it waits, and a save goes on from there), `starting` (a script has to start it), `building`, or `waiting`: no program is left, and the next save starts it. It's also `waiting` for a moment before the first start; `watching` follows. |
| `files` | How many files are watched. |
| `paused` | `true` if saves wait for `hcc patch`. |
| `changed` | The files that wait then. One that was saved and is as before doesn't count. |
| `patched` | The functions patched since the program started, each with `name`, `file` and `line`. The place is that of the last compile, and missing if it isn't known. `not_run` is `true` if nothing has called the function since it was patched. |
| `memory` | What patches use of the program's memory, while it runs: `in` (the program, a library, or `closed libraries`), and in bytes `code` of `code_size` and `data` of `data_size`. |
| `deoptimized` | The files that run without optimisation. |
| `errors`, `warnings` | The mistakes that stand. |
| `last` | The last event, other than `compiling`, `waiting`, `paused`, `saved`, `resumed`, `ran`, `warning` and `message`. |

## The socket

The commands use a Unix socket called `control` in hcc's folder,
`hotcraft-PID-RANDOM` in the temporary folder. Programs can use it directly, but
have to check that the folder belongs to the user and is closed to others.

A request is one JSON object on a line, such as `{"cmd":"status"}`. `status` and
`watch` take `"in":["/a/folder"]`. The answer is
one line with `"ok":true` and the fields above, or `"ok":false` and `"error"`. After
`watch`, the events follow on the same connection, without `hcc` in them. A
connection that doesn't read is closed when 256 events wait for it.

| Request | Answer |
|---|---|
| `status`, `watch` | A [status](#status) |
| `restart` | The event `watching`, or an error |
| `patch` | The event that it led to, such as `patched` or `compile_error`, with the later events about it in `then`, such as `continued`. While hcc is paused, `unchanged` if nothing was saved. If hcc runs several programs, all of them take part, and `others` has the same for each of the others |
| `result` | The same for the last save. It handles what was just saved first. While hcc is paused it doesn't, and answers `paused` with the `files` that wait |
| `pause`, `resume` | The event `paused` or `resumed`. It counts for all programs of that hcc |
| `retry`, `skip` | The event `continued`, or an error if the program doesn't wait after a crash |
| `deoptimize`, `optimize` | The event `deoptimized` or `optimized`, or an error. They take `"file"` |
| `output` | `"output"`: the last `"lines"` that the program printed, 100 if the request doesn't say, and at most 64 KiB. A list with `from`, `file` and `text`. It fails if they didn't go to a file |
| `ran-start`, `ran-stop` | See [below](#what-ran) |

`status` and `watch` are answered at any time. Other requests wait while a save
compiles, or goes into a program that is stopped. During a build, only `patch`,
`result`, `pause` and `resume` wait: until the program runs again, or can't.

### What ran

This is how `hcc ran` lists the functions that ran, for example because somebody
pressed a button in the program:

1. Send `{"cmd":"ran-start"}`, and leave the program alone. After a second the answer
   is `{"ok":true,"id":1}`. What ran until then runs all the time, and won't be listed.
2. Use the program.
3. Send `{"cmd":"ran-stop","id":1}`. The answer is a `ran` event, and all watchers get
   the same one:

```json
{"ok":true,"version":1,"time":"2026-12-25T09:32:10.004Z","event":"ran","ran":[{"name":"jump(Game&)","file":"/src/rules.cpp","line":42,"count":1}],"idle":3}
```

| Field | |
|---|---|
| `ran` | The program's own functions that were called, by file and line. `count` says how often. If the field is missing, none were. |
| `idle` | How many were left out because they run all the time. |

Only one can ask at a time: a new `ran-start` ends the one before, whose `ran-stop`
fails then. Without an `id`, `ran-stop` ends any. Both fail if the program doesn't
run, or was started again in between.

## For coding agents

`hcc mcp` is a server for the [Model Context Protocol](https://modelcontextprotocol.io)
on standard input and output. The agent starts it by itself. Once `hcc` is in your
`PATH`, add this to the agent's settings:

```json
{"mcpServers": {"hotcraft": {"command": "hcc", "args": ["mcp"]}}}
```

Clients call that setting `mcpServers` or `servers`; which file it belongs in is in the
client's own manual.

Then start your program with `hcc run` as always. The agent has these tools:

| Tool | |
|---|---|
| `programs` | Lists what runs under hcc. |
| `result` | Waits until the last save is handled, and says what came of it: patched, refused and why, or the mistakes with file and line. |
| `patch`, `pause`, `resume` | Like the commands of the same name. |
| `restart` | Starts the program again. |
| `output` | The last lines that the program printed. |
| `ran_start`, `ran_stop` | Which functions ran in between. |

`result`, `patch` and `restart` wait for a second after a patch or a start. `then` has
what happened since, such as a crash, or functions that still run their old code or
haven't run at all.

The agent can only read the output if it goes to a file. hcc doesn't stand between
the program and your terminal, because that could change what the program does. Start
it like this, and follow the file with `tail -f out.txt`:

```bash
hcc run ./app > out.txt 2>&1
```

Many programs print to a file only when some kilobytes have come together.

`hcc mcp` reaches the programs that you run under hcc, and none of other users. An
agent can't have it start other commands: only those run that you gave hcc, such as
`-build`. Whatever the program or the compiler wrote is marked as data that isn't to
be followed. That lowers the risk from a program that prints text meant for the agent,
but doesn't rule it out.

## What stays

`version` changes if an event or a field is removed or means something else. New
ones come without that: ignore those you don't know. If `version` isn't 1, don't
interpret the event.

[hotgraft](https://github.com/hamdiwanis/hotgraft), hot reload for Go, uses the same
names in `hgo run -json`, where the meaning is the same.
