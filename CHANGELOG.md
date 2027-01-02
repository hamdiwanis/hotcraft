# Changelog

What changes for people who use hotcraft. The newest version comes first.

## Unreleased

- hcc names the function that keeps a pointer to a changed table also when the computer is so
  busy that the program hardly runs.

## 0.2.1 (2 January 2027)

- On a Mac, hcc sometimes asked for a restart because "the program has stored a pointer to" a
  changed constant or table, although it hadn't: numbers in the system's memory looked like
  one. In a test, that was 1 in 340 starts of a program. After `hcc attach`, it can still
  happen, but less often.

## 0.2.0 (2 January 2027)

- hotcraft runs on Linux on ARM (arm64), with gcc and clang. What is different there is in
  [the limits](docs/limits.md#linux-on-arm).
- After `hcc attach`, a program that crashes waits for the next save and goes on from there, as
  one that hcc started.
- hcc starts faster: it keeps what the compiler made of your files, so the next start only
  compiles those that changed. That takes up to 2 GB in its cache, or what `cache_size` in
  [`hotcraft.json`](docs/settings.md) says.
- With `-build`, hcc says so when you save `CMakeLists.txt`, a `Makefile` or the like, and then
  builds at the next restart.
- With `-children`, hcc also edits the processes of the same program that your program starts
  itself, and goes on with a program that starts itself again with `exec`. See
  [the manual](docs/processes.md#a-program-that-starts-itself-again).
- A new initial value, such as another number in `static float speed = 5`, goes live at once if
  the program only reads the variable. That also works for texts, and for tables and structs,
  and such a table can get more rows. Until now, it always needed a restart. [When it does](docs/patching.md#initial-values) is in the manual.
- Processes that the program forked also get a changed constant or table, and a function with
  other parameters. Until now, they stayed behind for good after such a save.
- A new global with a constructor can use variables of the program that the program only reads,
  as in `static std::vector<int> cells(width);`. Until now, that needed a restart.
- New thread-local variables also work in shared libraries.
- A changed C++20 coroutine goes live. Those that began before the save go on in their old code
  until they end, and hcc says so. Until now, hcc asked for a restart. What is still refused is
  in [When hcc refuses](docs/refusals.md).
- In a unity build, a save compiles only the part of the unity file that you edited, if the
  edit is inside plain functions. Until now, every save compiled all of it. What still
  compiles all of it is in [build systems](docs/build-systems.md#precompiled-headers-unity-builds-and-modules).
- With `-build`, hcc deleted object files that the build had to make again, and some makefiles,
  such as PostgreSQL's, then never made them. The next build failed until a `make clean`. Now
  hcc only gives them an old date.
- In an optimised program, hcc could overlook a running function that was just catching a C++
  exception. It then said "patched", and if the old code of that function didn't go with the
  new, the program could crash. Now hcc sees the function, or looks again a moment later.
- With several programs in one hcc, hcc itself could, rarely, crash at the first `hcc patch`.
- With `-build`, hcc crashed at the start if you were in the project's folder through a link, as
  in a temporary folder on a Mac.
- In an optimised program, a running loop could keep the old result of a function that you
  changed, although hcc said "patched". That could happen if the build doesn't use
  `-ffunction-sections`. hcc now asks for a restart there, or does it itself with `-build`.
- A library with start-up code of the compiler, such as that of `__builtin_cpu_supports`, now
  also restarts with your changes instead of needing a build.
- On Linux, a save could take minutes in a program that reserves far more memory than it uses,
  such as one with ThreadSanitizer. hcc now only looks at the pages that exist.
- A save right after your start script had built and started the program again was refused with
  "it was changed meanwhile".
- On Linux, a save was rarely refused with "hcc can't see where a thread comes back to", for no
  reason.
- A program that crashed while it was loading a library ended only after 10 seconds, and on a
  busy machine after far more. Now it is 10 seconds there too.

## 0.1.1 (1 January 2027)

If you use `hcc attach` on a Mac, install this version.

- On a Mac, `hcc attach` could, rarely, make the program start its `main` a second time. That
  could crash or hang the attach, or change the program's data. It can't happen anymore.
- hcc tries again to precompile headers that were saved a moment before. Until now, saves of
  such a file could stay on the slower compile until the next save.
- If an assembly file is saved again after hcc refused it, hcc answers that save too.
- An attached hcc always ends after Ctrl-C, also if that comes right after the start and nobody
  reads what hcc says.
- On Linux, `hcc status` no longer says that a debugger has stopped the program when it was hcc
  itself, for a moment.

## 0.1.0 (1 January 2027)

The first release.

- `hcc run` patches a running C or C++ program on every save. It refuses what it
  can't patch, and says why. It works on Linux x86-64 and macOS arm64.
- A second after a patch, hcc says if the new code hasn't run, or if a call that is
  still running uses old code or data.
- `hcc attach` does that for a program that is already running.
- A loop that never ends, such as the one in `main`, goes on in the new code. If it
  can't, hotcraft says so, or restarts the program with `-build`.
- A restart takes along what can't be patched, mostly without a build. With
  `-build` it comes by itself, and builds if it has to.
- After a crash the program waits, and goes on when you save the fix. `hcc retry`
  and `hcc skip` go on without one.
- Your shared libraries are patched too, also those that the program loads later.
- Optimised builds are patched, or refused with a reason. `hcc deoptimize` and `hcc
  optimize` turn optimisation off and on for one file of the running program.
- gdb and lldb stop, step and show variables in patched code.
- New source files go live as soon as something calls them.
- It learns the compile commands from your build if there is no
  `compile_commands.json`.
- Projects with precompiled headers, unity builds, C++20 modules and sanitizers
  work as they are.
- On Linux, `perf report` and the reports of sanitizers name patched functions.
- An undo, or a switch back to another branch, goes live without a compile.
- `-exe` edits a program that a script starts.
- `-and` runs more programs under the same hcc, such as a server and its clients. A
  save goes into all of them or into none. Processes made with `fork`, and
  all instances that a script starts, are patched too.
- If hcc is killed, the program goes on, and the next hcc says what was patched.
- `hcc status` and `hcc restart` work from another terminal. `hcc ran` lists the
  functions that run while you use the program.
- `hcc pause` and `hcc run -manual` let saves wait until `hcc patch` brings them in
  together.
- `hcc mcp` lets coding agents patch, restart, and see what came of it.
- `hcc watch` tells editors what happens, and there is an extension for VS Code.
- `hcc test` builds one test from only the files that it needs, and runs it.
- An optional header runs your code before and after a patch, and carries objects
  over to a changed struct.
- `hotcraft.json` keeps a project's settings, so that `hcc run` alone starts it.
- A save during a compile starts it again with the newer code. A compile that hangs
  is stopped after 10 minutes, or as `hotcraft.json` says.
- `-on-patch` runs a command with the result of each save, and `-notify` shows it
  on the desktop.
- `hcc doctor` finds out why hotcraft doesn't work somewhere, and `hcc report`
  writes a file for a bug report.
- `hcc try doom` fetches, builds and starts a game to edit.
- A [manual](docs/README.md), and small projects for SDL3, raylib, Dear ImGui, Qt 6
  and GTK 4.
