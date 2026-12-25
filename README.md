<p align="center">
  <img src="docs/logo.svg" alt="hotcraft" width="440">
</p>

Hot reload for C and C++: save a file and the running program picks up the
new code, keeping its memory, threads and open connections. No library to
link, no `update()` call, no splitting your program into a DLL.

![Three saves change a running platformer: higher jumps, an evening sky, and a hat for the hero](docs/demo.gif)

**Status: feasibility prototype.** Not ready to use. See
[docs/prototype-plan.md](docs/prototype-plan.md) for what it has to prove and
[docs/spike-results.md](docs/spike-results.md) for what it has proved so far.

```bash
hcc run -p build -build "cmake --build build" -- ./build/app
```

`hcc` is hotcraft's command.

`-build` is the command that builds your program. hotcraft runs it at the
start. When a change can't be patched, such as a new field in a struct, or can't
take effect, such as an edit in `main` before its loop, hotcraft starts
the program again with all your changes in it, without a build, and what
the program had in memory is gone. If only a build can make the change, hotcraft
runs one: the old program goes on until the new one is ready.

Without `-build`, hotcraft tells you when a restart is needed and leaves it to
you. The program's file on disk stays as you built it, so build it yourself
before you run it without hotcraft.

After a crash the program waits, and hotcraft says where it was. Save the fix,
and it goes on with everything it had in memory: the function you fixed runs
again. Or leave that function with `hcc skip`. If going on isn't safe, because
the heap is damaged or a lock would stay taken, hotcraft says why and lets the
program end, and with `-build` your next save starts it again.

A loop that never ends, such as the one in `main`, goes on in the new code. If
hotcraft can't move it, it says why.

A new source file goes live as soon as something calls it, even if the build
doesn't know it yet. In a shared library, it needs a restart.

From another terminal, `hcc status` shows what runs and which functions are
patched, and `hcc restart` starts the program again with everything you saved.
Ctrl-\ in hcc's own terminal does the same, unless the program takes over the
keyboard. If several programs run, add `-pid N`.

**Several files at once.** `hcc pause` lets saves wait, for example while you change
branches. `hcc patch` then brings them in as one patch, and `hcc resume` goes back
to a patch with every save. `hcc run -manual` starts paused. While it is paused,
hotcraft doesn't restart the program by itself either.

For VS Code there is an [extension](editors/vscode): compile errors in the editor,
a list of what is patched, and a restart button. Other editors can use
`hcc watch` in the same way, see [docs/protocol.md](docs/protocol.md).

Coding agents can use `hcc mcp`: patch, get the result of a save, restart, and read
what the program prints. [This](docs/protocol.md#for-coding-agents) sets it up.

For a program that uses the whole terminal, `-log FILE` sends hotcraft's
messages to a file.

`-p` is the folder with `compile_commands.json`. A project without that file,
such as one with a plain Makefile, doesn't need it: leave out `-p`, and
hotcraft learns the commands while `-build` runs.

```bash
hcc run -build make -- ./app
```

A build only runs what is out of date. If the program was built before, run
`make clean` once, so that hotcraft sees every file. It remembers the commands
after that, and names the files that it doesn't know.

Build with `-g`; nothing else about the program changes. More saves work in a
debug build (`-O0`). In an optimised one, a change gets into every function that
the compiler copied the code to. hotcraft patches all of them, or refuses the
save and says why.

A debugger shows little of optimised code. `hcc deoptimize FILE` gives one source
file of the running program unoptimised code, and `hcc optimize FILE` puts it
back, with your edits. Use both while no debugger is attached.

Shared libraries of your project are patched like the program itself, also
plug-ins that it loads later with `dlopen`. An edit to one that isn't loaded
goes live when it is.

With `-notify`, a desktop notification tells what a save led to, and `-on-patch CMD`
[runs a command](docs/settings.md#a-command-after-each-save) then.

To start with `hcc run` alone, put the program and the build command into a
[settings file](docs/settings.md).

A program can choose the moment when it is patched, run code before and after,
and keep its objects when a struct changes, with one
[optional header](docs/hooks.md).

To edit a program that is already running, give its process number:

```bash
hcc attach -p build PID
```

Its sources must be the ones it was built from. When hotcraft ends, the program
goes on with the code it has. hotcraft can attach again if it hasn't patched
anything; after a patch, start the program again first. It never restarts a
program that it didn't start, and such a program doesn't wait after a crash.

`hcc attach` works on Linux x86-64 with a dynamically linked program. Many
systems let only root look into a program that is already running: use `sudo hcc
attach`, or start the program with `hcc run`, which needs no rights. On macOS it
goes through `lldb` and hasn't been tried yet.

**What ran?** While `hcc run` runs your program, type `hcc ran` in a second
terminal. Leave the program alone for a second, then press a button in it, and
Enter in the terminal. hcc lists which of your functions that ran, where they are,
and how often they were called:

```
rules.cpp:42: jump(Game&, float)
sound.cpp:12: Beep::play(int) ×2
```

Functions that run all the time, such as those that draw a frame, are left out.
`hcc ran -edit` then opens the one you pick in your `$EDITOR`.

After a change to a header that everything includes, a full build can take
minutes. `hcc test` compiles only the files that one test needs, and runs the
test with hot reload:

```bash
hcc test tests/shapes_test.cpp -- '--gtest_filter=Shapes.*'
```

The project must have been built once, with Ninja or with Makefiles from CMake,
and needs a `compile_commands.json`.
hotcraft says how many files of the real test program it left out;
[here](docs/spike-results.md#one-test-before-the-build-ends) is when that can
make a difference.

## With a debugger

Attach gdb or lldb to the running program, with the pid that hotcraft prints:

```bash
gdb -p PID
lldb -p PID
```

Breakpoints, stepping, variables and backtraces work in patched code, and you
can save while the debugger is attached. A breakpoint on a line or a function
moves into the new code with the patch. While the debugger has the program
stopped, a save waits until it goes on.

On macOS, tell lldb first to look for patched code (not tried on a Mac yet):
`settings set plugin.jit-loader.gdb.enable on`. On Ubuntu, only root may attach
to a program that is running already, unless you allow it with
`sudo sysctl kernel.yama.ptrace_scope=0`.

VS Code attaches with the same gdb. This is for `launch.json`, and also not tried
yet:

```json
{ "name": "attach", "type": "cppdbg", "request": "attach", "MIMode": "gdb",
  "program": "${workspaceFolder}/build/app", "processId": "${command:pickProcess}" }
```

[docs/spike-results.md](docs/spike-results.md#debuggers) has the details and what
doesn't work.

## Install

There is no release yet, so build it from source for now. It needs Go 1.25:

```bash
git clone https://github.com/hamdiwanis/hotcraft && cd hotcraft
go build -o bin/hcc ./cmd/hcc
```

From the first release on, there are three more ways. Homebrew:

```bash
brew install hamdiwanis/tap/hotcraft
```

A download for Linux x86-64. For a Mac with Apple silicon, take `darwin-arm64`:

```bash
curl -fsSL https://github.com/hamdiwanis/hotcraft/releases/latest/download/hcc-linux-amd64.tar.gz | tar -xzf - hcc
sudo mkdir -p /usr/local/bin && sudo install hcc /usr/local/bin/
```

And Go: `go install github.com/hamdiwanis/hotcraft/cmd/hcc@latest`.

hotcraft needs a C compiler too. At the first start it builds the small library
that it loads into your program.

## If something doesn't work

`hcc doctor` checks your computer, and with what you give `hcc run` also your
program: the compiler, the compile commands, debug information, optimisation,
sanitizers, and whether a small test program can be patched here. It says how
to repair what it finds.

`hcc report` writes all that into a file, with hcc's messages from the last run,
for a bug report. It sends nothing: read the file, then pass it on yourself.

With `-v`, `hcc run` also shows how it compiles your files.

## Something to try it on

```bash
hcc try doom
```

This fetches [Chocolate Doom](https://github.com/chocolate-doom/chocolate-doom)
and the free levels of [Freedoom](https://freedoom.github.io) into a folder
called `doom`, builds them, starts the game and names a few lines to change. It
needs CMake and SDL2, and says how to install them if they're missing. To start
over, delete the folder.

The game in the recording is [examples/game](examples/game). It has a list of
edits to try too.

## What it leaves on your computer

hotcraft sends nothing anywhere. It opens no network connection, looks for no
updates and counts nothing. The one exception is `hcc try`, which fetches the
program that you ask for.

To uninstall it, end the programs that run under it, then delete:

- the command: `brew uninstall hotcraft`, or `rm "$(command -v hcc)"`
- `~/.cache/hotcraft`, on a Mac `~/Library/Caches/hotcraft`. It has the small
  libraries that hotcraft built, the compile commands that it learned from your
  builds, the programs of `hcc test`, and its messages from the last run of each program. If you set
  `XDG_CACHE_HOME`, it is in there on Linux
- the folders called `hotcraft-` and a number in `$TMPDIR` or `/tmp`. There are
  none, unless hcc was killed. The next hcc deletes those too

In your projects, there is only what you put there: `hotcraft.json`,
`hcc-report.txt`, or the folder of `hcc try`.

See also the [changelog](CHANGELOG.md), and how to
[report a security problem](SECURITY.md).

Sister project of [hotgraft](https://github.com/hamdiwanis/hotgraft), which
does the same for Go.

Apache-2.0.
