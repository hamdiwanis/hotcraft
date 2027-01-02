<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# Settings

With a file called `hotcraft.json` in your project, `hcc run` alone starts the
program:

```json
{
  "program": "./build/game",
  "args": ["-level", "2"],
  "build": "cmake --build build",
  "compile_commands": "build"
}
```

hcc looks for it in the folder where you start it, then in the ones above.
Paths in it start at its own folder, and the program and the commands run
there. What you write after `hcc run` wins over the file. With another program
there, `args`, `exe` and `and` don't count either.

hcc reads the file when it starts. If you change it later, hcc reminds you to
start it again.

`hcc attach` uses the file too, except for the program and the build. `hcc test`
and `hcc try` don't.

| Setting | What it does |
|---|---|
| `program`, `args` | The program and its arguments |
| `and` | A list of [other programs](processes.md) with their arguments, each as in `-and` |
| `exe` | Same as `-exe`: the program to edit, if `program` is a script that starts it |
| `build` | Same as `-build` |
| `compile_commands` | Same as `-p` |
| `log` | Same as `-log` |
| `ignore` | A list of files and folders. A save there does nothing by itself; the next save of a file that uses it takes the change along |
| `drop_options`, `add_options` | Lists of compiler options to leave out or to add when hcc compiles, such as `"-Werror"` |
| `generate` | A command that makes generated code. hcc runs it after a save, before it compiles. Your build has to do the same, because hcc leaves it out when it builds |
| `generate_from` | A list of the files that this command reads, such as `"protos/*.proto"`. hcc watches them too, and only runs the command when one of them was saved. Without this list, it runs on every save of a source file, which doesn't work with `and` |
| `on_patch` | Same as `-on-patch`, see below |
| `children` | Same as `-children`: `true` also edits the program where it [starts itself again](processes.md#a-program-that-starts-itself-again) |
| `manual` | Same as `-manual`: `true` starts paused, and saves wait for `hcc patch` |
| `notify` | Same as `-notify`: `true` shows on the desktop what a save led to |
| `jobs` | How many files hcc compiles at once. Otherwise, two fewer than there are processor cores. Precompiled headers are made on top of that, one at a time, with low priority |
| `compile_limit` | After how many seconds hcc stops a compile that hangs, and says so. Otherwise 600; `0` is no limit. It doesn't count for your build |
| `cache_size` | How many MB of compiled files hcc keeps for its next start, which then only compiles what changed. Otherwise 2000; `0` keeps none. All your projects share them, and what wasn't used for longest goes first |

`ignore` and `generate_from` work like `.gitignore`: `"third_party"` or
`"*.pb.h"` counts in any folder, `"gen/version.h"` only there. `*` stands for
any part of a name.

`drop_options` and `add_options` only take options about warnings and
messages. Others, such as `-O2` or `-D`, may change the code, and then a patch
wouldn't fit the running program. Change those in your build.

A misspelled setting is an error, with its line.

## A command after each save

`on_patch`, or `-on-patch CMD`, runs a command when a save was patched, was
refused or didn't compile, when the program was started again, and a second after a
patch if some of its functions haven't run since. It gets the result in environment
variables:

| Variable | What is in it |
|---|---|
| `HOTCRAFT_RESULT` | `patched`, `not_run`, `refused`, `error` or `restarted` |
| `HOTCRAFT_TEXT` | What hcc says about it |
| `HOTCRAFT_FILES` | The saved files, one per line |
| `HOTCRAFT_FUNCTIONS` | The patched functions, or those that haven't run, one per line |
| `HOTCRAFT_PID` | The process id of the program, if it runs |

For example, this has the program reload its levels after a patch:

```json
"on_patch": "[ $HOTCRAFT_RESULT != patched ] || kill -USR1 $HOTCRAFT_PID"
```

hcc doesn't wait for the command, but starts it only when the one before has
ended. If 100 results wait, hcc drops new ones and says so. A text of more than 32 KiB
is cut. What the command prints appears among hcc's own messages.

## It runs commands

A `hotcraft.json` is as trusted as a Makefile: hcc runs what is in it. Read it
before you start hcc in a project from somebody else. `hcc run` prints the
program and the commands that it takes from the file. If another user could have
written it, hcc doesn't use it, unless the folder where you start hcc is theirs too:
[whose files hcc trusts](../SECURITY.md#whose-files-it-trusts).
