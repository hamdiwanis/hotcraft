<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# For editors: talking to a running hcc

An editor needs three commands. They print JSON, one object per line, on
standard output. Mistakes go to standard error, with exit status 1.

| Command | What it does |
|---|---|
| `hcc watch [DIR...]` | Prints what happens in every running `hcc run` of this user, until it is stopped. |
| `hcc status -json [-pid N]` | Prints the status of each running hcc, or of one. |
| `hcc restart [-pid N]` | Restarts the program, and ends when it runs again. The text on standard output is for people. |

`N` is the process id of hcc or of the program.

The [VS Code extension](../editors/vscode) works this way.

## hcc watch

Start it once and keep it running. It finds each `hcc run` by itself, also those
that start later. With folders, only programs count that are in one of them, or
are built from a file in one of them. It ends when the process that started it
ends.

Every line has `hcc`, the process id of the hcc that it is about, and `event`:

```json
{"hcc":4711,"event":"attached","status":{"hcc":4711,"pid":4720,"program":"/src/build/app","state":"running","files":12}}
{"hcc":4711,"event":"compiling","files":["/src/main.cpp"]}
{"hcc":4711,"event":"error","mark":"✗","text":"compile error\n...","files":["/src/main.cpp"],"diagnostics":[{"file":"/src/main.cpp","line":26,"column":9,"severity":"error","message":"expected ';'"}],"ms":180}
{"hcc":4711,"event":"patched","mark":"✓","text":"patched label() · 210ms","files":["/src/main.cpp"],"functions":["label()"],"ms":210}
{"hcc":4711,"event":"ended","code":0}
```

| Event | When | Its own fields |
|---|---|---|
| `attached` | First, for each hcc. Again if `hcc watch` fell so far behind that events are missing: forget what you knew. | `status` |
| `compiling` | A save was seen. | `files` |
| `patched` | The save is live. | `functions`, `added`, `kept`, `warning`, `files`, `ms`, `diagnostics` |
| `unchanged` | The save compiled, and no function is different. | `kept`, `files`, `ms`, `diagnostics` |
| `error` | The save doesn't compile, or the build failed. The program goes on. | `diagnostics`, `files`, `ms` |
| `refused` | The save can't be patched in. With `-build`, a build and a restart follow. | `reasons`, `files`, `ms`, `diagnostics` |
| `still-running` | A second after a patch, these functions still run their old code. | `functions` |
| `building` | The `-build` command runs. | |
| `restarted` | The program runs again. | `pid`, `ms`, `diagnostics` |
| `crashed` | The program crashed, and hcc waits for a save. | `signal` |
| `ended` | Last, for each hcc. | `code`, unless hcc was killed |
| `message` | Anything else that hcc says. | |

| Field | |
|---|---|
| `text`, `mark` | What hcc prints in its terminal, and the sign before it. |
| `diagnostics` | All mistakes that stand after this event, also in files that this save didn't touch. If the field is missing, there are none. Events that don't list it above say nothing about mistakes. |
| `functions` | Names, as a C++ programmer would write them. |
| `added` | New functions and variables. |
| `kept` | Variables whose new initial value waits for a restart. |
| `warning` | Why the patch may have no effect, such as an optimised build. |
| `reasons` | Why the save was refused. |
| `files` | Full paths of the saved files. |
| `ms` | Milliseconds since the save was seen. |
| `pid` | The program's process id. |
| `code` | hcc's exit status. |

A diagnostic has `file` (a full path), `line`, `column`, `severity` (`error`,
`warning` or `note`) and `message`. Lines and columns start at 1. The column
counts bytes, whichever compiler it is from: gcc itself counts a tab as up to 8.
It is missing if the compiler gave none. A message whose file hcc can't find is
only in `text`. A note belongs to the error or warning before it.

## Status

`hcc status -json` prints this for each hcc, and `attached` has it as `status`:

| Field | |
|---|---|
| `hcc` | The process id of hcc. |
| `pid` | The program's process id. Missing if it isn't running. |
| `program`, `args`, `build` | What was started, and the `-build` command. |
| `state` | `running`, `building`, or `waiting`: the program crashed, and the next save starts it. |
| `files` | How many files are watched. |
| `patched` | The functions patched since the program started, each with `name`, `file` and `line`. The place is that of the last compile, and missing if it isn't known. |
| `diagnostics` | The mistakes that stand. |
| `last` | The last event, other than `compiling` and `message`. |

## The socket

The commands use a Unix socket called `control` in hcc's folder,
`hotcraft-PID-RANDOM` in the temporary folder. Programs can use it directly, but
have to check that the folder belongs to the user and is closed to others.

A request is one JSON object on a line: `{"cmd":"status"}`, `{"cmd":"restart"}` or
`{"cmd":"watch"}`. The first and the last take `"in":["/a/folder"]`. The answer is
one line with `"ok":true` and the fields above, or `"ok":false` and `"error"`. After
`watch`, the events follow on the same connection, without `hcc` in them. A
connection that doesn't read is closed when 256 events wait for it.

A request waits while a save compiles, but not during a build.

## What stays

From the first release on, events and fields keep their names, types and meaning.
New ones will come: ignore those you don't know.
