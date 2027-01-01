<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# Commands

`hcc` without anything else shows them all in short, and `hcc help run` explains one.

| Command | What it does |
|---|---|
| `hcc run` | Starts a program and patches it on every save. See [getting started](start.md) |
| `hcc attach` | Does that for a program that is [already running](#hcc-attach) |
| `hcc test` | Builds and runs [one test](#hcc-test) from only the files that it needs |
| `hcc status` | Shows what runs under hcc, which functions are patched and which of them haven't run since, and how much memory the patches take |
| `hcc restart` | Starts the program [again](restart.md), with everything you saved |
| `hcc retry`, `hcc skip` | After a [crash](restart.md#crash): runs the function again, or leaves it |
| `hcc deoptimize`, `hcc optimize` | Gives one file code that a [debugger](restart.md#optimised-code-in-a-debugger) can follow, and puts it back |
| `hcc pause`, `hcc patch`, `hcc resume` | Let saves [wait](#several-files-at-once), and bring them in together |
| `hcc ran` | Lists the [functions that ran](#hcc-ran) while you did something |
| `hcc doctor` | Checks the computer and the program. See [troubleshooting](troubleshooting.md) |
| `hcc report` | Writes a file for a bug report |
| `hcc try` | Fetches, builds and starts a well-known program, ready to edit |
| `hcc watch` | Tells [editors](protocol.md) what happens |
| `hcc mcp` | Lets [coding agents](protocol.md#for-coding-agents) patch, restart, and see what came of it |
| `hcc version` | Shows the version |

`status`, `restart`, `retry`, `skip`, `deoptimize`, `optimize`, `pause`, `patch`,
`resume` and `ran` are for another terminal, while hcc runs the program.

## Options

For `hcc run`. Most also work with `hcc attach`, `hcc test` and `hcc try`; `hcc help attach`
shows which. `hcc doctor` and `hcc report` accept the same options, and use those that say
what is started and how it is built. Some can be in a [settings file](settings.md) instead.

| Option | What it does |
|---|---|
| `-p DIR` | The folder with `compile_commands.json`. Without it, hcc looks in the program's folder, and for a test in each folder above it and the `build` folder there |
| `-build CMD` | The command that builds the program. See [your build system](build-systems.md) |
| `-exe FILE` | The program to edit, if a [script](#a-script-that-starts-the-program) starts it |
| `-children` | Also edits the program where it [starts itself again](processes.md#a-program-that-starts-itself-again), such as a server that starts its workers |
| `-manual` | Starts paused: saves [wait](#several-files-at-once) for `hcc patch` |
| `-log FILE` | Writes hcc's messages to a file, for a program that uses the whole terminal. Read them with `tail -f FILE` in another one |
| `-v` | Shows how long things took, whether saves of a file are faster now or why not, and the command for each file that hcc compiles |
| `-notify` | Shows on the desktop what a save led to |
| `-on-patch CMD` | Runs a command [after each save](settings.md#a-command-after-each-save) |
| `-and "PROGRAM ARGS..."` | Runs [another program](processes.md) too, and patches both together. It can be there several times |

You can run the commands that `-v` shows yourself, except for a file that uses C++20
modules. Where one starts with `env`, put in the values of the variables first: hcc
shows `CPATH=…`, because a value can be a secret.

And for single commands:

| Option | For | What it does |
|---|---|---|
| `-pid N` | those for another terminal | Which program, if several run under hcc |
| `-json` | `status` | Prints it for [editors and scripts](protocol.md) |
| `-seconds N` | `ran` | Watches for so many seconds, not until you press Enter |
| `-edit` | `ran` | Opens one of the functions in your editor |
| `-target NAME` | `test` | Which program to build, if the test is part of several |
| `-n` | `test` | Builds it, but doesn't run it |
| `-dir DIR` | `try` | Where to put the program |

## A script that starts the program

Name the program with `-exe`, and give hcc the script:

```bash
hcc run -p build -exe build/app -- ./run.sh
```

hcc edits only that program and leaves alone what else the script runs. If the
script starts the program again, hcc patches that one in the same way, with your
changes so far. A [restart](restart.md) runs the whole script again.

The program has to inherit the environment from the script, so `sudo` and `env -i`
in there don't work. If the script runs the program several times at once, hcc [edits all
of them](processes.md#a-script-that-starts-the-program-several-times).

## Several files at once

`hcc pause` lets saves wait, for example while you change branches. `hcc patch` then
brings them in as one patch, and says what came of it. `hcc resume` goes back to a
patch with every save. `hcc run -manual` starts paused. While it is paused, hcc
doesn't restart the program by itself either.

## hcc attach

```bash
hcc attach -p build PID
```

This edits a program that is already running, without a restart. `PID` is its
process number. Without `-p`, hcc looks for `compile_commands.json` next to the
program, and otherwise uses the commands that it learned from an earlier `-build`.
If that file belongs to somebody else, for example because you are root, hcc wants
`-p`: it [runs no commands of other users](../SECURITY.md#whose-files-it-trusts) that
you didn't name. With `sudo`, your own files are fine. The sources must be the ones
the program was built from.

When hcc ends, or is killed, the program goes on with the code it has. Another hcc
can attach if nothing was patched. After a patch it refuses, and says which
functions were patched and when: start the program again first. If only your
libraries were patched, it attaches and leaves those alone. You can attach as often
as you like, but patched libraries and `hcc ran` each leave some memory in use: after
about 60 such times, or 6 on Linux on ARM, the program needs a restart. hcc never restarts a
program that it didn't start.

After a [crash](restart.md), such a program waits for the next save too. If you end hcc
then, the program ends. It also ends if its stack is full, and if it crashes when no hcc
is there.

On Linux the program has to be dynamically linked, with glibc 2.34 or newer. With an
older glibc, it also has to be linked with `-pthread` and `-ldl`. Many systems let only
root look into a program that is already running: use `sudo hcc attach`, or start the
program with `hcc run`, which needs no rights. On macOS it goes through `lldb`, which stops the program for about a second. What it refuses is in
[troubleshooting](troubleshooting.md#when-hcc-cant-attach).

## hcc test

After a change to a header that everything includes, a full build can take
minutes. This compiles only the files that one test needs, and runs the test
with hot reload:

```bash
hcc test tests/shapes_test.cpp -- '--gtest_filter=Shapes.*'
```

What is after `--` goes to the test. The project must have been built once, with
Ninja or with Makefiles from CMake, and needs a `compile_commands.json`. hcc says
how many files of the real test program it left out;
[here](spike-results.md#one-test-before-the-build-ends) is when that can make a
difference.

## hcc ran

You see a button and want to know which code is behind it. While `hcc run` runs your
program, type `hcc ran` in a second terminal. Leave the program alone for a
second, then press the button, and Enter in the terminal:

```
rules.cpp:42: jump(Game&, float)
sound.cpp:12: Beep::play(int) ×2
```

These are your functions that ran, where they are, and how often they were
called. Those that run all the time, such as the ones that draw a frame, are left
out. So is a function that was already running, such as `main`. `hcc ran -edit`
opens the one you pick.

## Environment variables

| Variable | What hcc does with it |
|---|---|
| `CC`, `CXX` | `CC` is the compiler for the small library that hcc loads into your program. While it learns the commands of a build, hcc also watches for the compilers that these name |
| `VISUAL`, `EDITOR` | The editor for `hcc ran -edit` |
| `XDG_CACHE_HOME` | On Linux, where hcc keeps its files, in a folder called `hotcraft`. Otherwise that is in `~/.cache`. Only you may be able to write there. As root, hcc uses root's own `~/.cache` if this folder belongs to somebody else, as with `sudo` |
| `TMPDIR` | Where hcc puts temporary files. Otherwise that is `/tmp`, also if the folder belongs to somebody else, as with `sudo -E`, or if everybody can write to it and it isn't sticky. If its path has a `=` and you use clang, saves take longer, and hcc refuses one that comes before it has compiled the file once. A path of more than about 60 characters is too long for the sockets in there, and hcc says so |
| `LD_PRELOAD`, `DYLD_INSERT_LIBRARIES` | The libraries that you preload, such as an allocator or a profiler, stay in your program and in what it starts. hcc adds its own to them, and takes that out of the variable again when your program starts |

hcc also keeps the values of variables that change what a compiler does, such as
`CPATH` and `SDKROOT`, while it learns the commands of a build. It compiles with them
later. [All of them](#variables-that-change-what-a-compiler-does) are at the end.

A command from `-on-patch` gets [its own](settings.md#a-command-after-each-save).

Four are for finding a mistake in hcc. If one of them helps, please [report
it](troubleshooting.md#report-a-problem):

| Variable | What it does |
|---|---|
| `HOTCRAFT_FAST=off` | hcc makes no precompiled headers of its own. Saves take longer |
| `HOTCRAFT_CACHE=off` | hcc uses no compiled files from before, and keeps none for the next start. With a path instead of `off`, it keeps them in that folder |
| `HOTCRAFT_PAUSE=signals` | hcc pauses the threads without ptrace, on Linux |
| `HOTCRAFT_RESTART=build` | Every restart runs the build |

## Variables that change what a compiler does

| Variable | For |
|---|---|
| `C_INCLUDE_PATH`, `CPLUS_INCLUDE_PATH`, `OBJC_INCLUDE_PATH`, `OBJCPLUS_INCLUDE_PATH`, `COMPILER_PATH`, `GCC_EXEC_PREFIX`, `SOURCE_DATE_EPOCH`, `CCC_OVERRIDE_OPTIONS`, `CCC_ADD_ARGS` | gcc and clang. Also `CPATH` |
| `DEVELOPER_DIR`, `MACOSX_DEPLOYMENT_TARGET`, `IPHONEOS_DEPLOYMENT_TARGET` | Apple's tools. Also `SDKROOT` and `TOOLCHAINS` |
| `CCACHE_COMPILER`, `CCACHE_PATH`, `CCACHE_PREFIX` | ccache |
| `NIX_CC`, `NIX_LDFLAGS`, `NIX_BINTOOLS`, `NIX_HARDENING_ENABLE`, `NIX_STORE`, `NIX_BUILD_TOP`, `NIX_APPLE_SDK_VERSION` | Nix. Also those that start with `NIX_CFLAGS_`, `NIX_CXXSTDLIB_` or `NIX_ENFORCE_` |

hcc keeps no others, except the `PATH` of a compiler that the build calls by its name.
`NIX_CONFIG`, for example, can have a password.
