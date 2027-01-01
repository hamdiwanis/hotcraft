<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# Backlog: from prototype to Live++ alternative

[Live++](https://liveplusplus.tech/) is the tool to measure against. It runs on
Windows, Xbox and PlayStation. Linux is
["under investigation"](https://liveplusplus.tech/roadmap.html) there, and macOS
isn't mentioned. So the goal is: **what Live++ does, for Linux and macOS,
without changing your program.** Windows comes [last](#step-4-windows-after-all-the-rest).

Sizes compare with work that is already done. **S** is like the check for
optimised builds, **M** like automatic restart, **L** is several of those.

"State" says how far each item is, and what is missing.

Where hotcraft stands today is in [hotcraft and Live++](compared.md#hotcraft-and-live).

## Step 1: a first version people can use

After this, hotcraft is an honest alternative for debug builds.

| # | Feature | Why | Done when | Size | State |
|---|---|---|---|---|---|
| 1 | **Loops in `main`** | Small programs, raylib's first example among them, have their loop there. A newcomer edits it and nothing happens. | With `-build`, the program restarts by itself when the changed function never returns. | S | done |
| 2 | **Fast start** | Every file is compiled once at the start: 5 to 7 s for btop on a Mac, 52 s in CI. | Watching starts within a second or two, from the object files of your own build. | M | done, but for the first start with a project: watching starts at once, but hotcraft compiles every file in the background instead of using your object files ([why](spike-results.md#fast-start)), and a save before that is done waits for it, unless it only changes function bodies in one source file. Later starts only compile what changed |
| 3 | **No `compile_commands.json` needed** | Projects with a plain Makefile, such as Redis, don't have one. | hotcraft records the commands while `-build` runs. | M | done |
| 4 | **Six real programs** | It decides whether hotcraft can be trusted. | 20 ordinary edits each on Doom, Redis, OpenTTD, Dear ImGui, tmux and SQLite, on both systems: never a wrong "patched", and at least 80% of function edits go live. | M | done: on Linux, 103 of 106 function edits go live, on a Mac 102, and none is wrong ([results](real-programs.md)). The test is `go run ./tools/realworld`, run by hand |
| 5 | **A window on Linux** | No program with a window has run there yet. | The demo game takes its three edits on Linux. | S | done |
| 6 | **Shared libraries** | Engines and larger programs are split into them. | An edit in a `.so` or `.dylib` goes live, also if it was loaded later. | L | done |
| 7 | **Debugger** | Nobody gives up breakpoints. | gdb and lldb stop, step and show variables in patched code. | L | done, on macOS with lldb. `step` from a caller into a patched function only works in gdb with gcc builds |
| 8 | **Release** | C and C++ developers may not have Go. | Ready-made downloads, a Homebrew package and install steps in the README. The repository is public. | S | done: 0.1.0 is out, see [release.md](release.md) |

## Step 2: what Live++ is known for

| # | Feature | Live++ calls it | Done when | Size | State |
|---|---|---|---|---|---|
| 9 | **Crash, fix, continue** | Hot-Fix | The crashed program waits. You save the fix, and it goes on by running the function again or leaving it. | L, a small experiment first | done |
| 10 | **Fast restart** | Hot-Restart | A restart takes the patches along and skips the build. A key restarts on demand. | M | done, but on macOS new thread-locals still need a build. What else needs one is in [spike-results.md](spike-results.md#restart-with-the-changes) |
| 11 | **Fewer refusals** | – | New globals with a constructor, new thread-locals, safe lambda changes and new source files go live. | L, one at a time | New globals with a constructor: done, except those that use variables that the program changes, and with gcc before 13. New thread-locals: done, except on Linux in optimised files, `inline` ones in libraries, and a second one with a constructor in the same file; on macOS the first one needs a build. Lambda changes: done. New source files: done, except in libraries. |
| 12 | **Hooks and a safe moment** | Hooks, synchronized agent | A small optional header: run code before and after a patch, and patch only between two frames. | M | done |
| 13 | **Changed structs** | Structural changes | With hooks from 12, a program can carry its objects over to a new layout. | M | done |
| 14 | **Optimised builds** | – | The nine test edits work at `-O2`, or are refused. Never silently without effect. | L | done. An edit that gets into `main()` is refused, and so are `-flto` builds. A type of a function pointer that loses `noexcept` or `noreturn` isn't noticed |
| 15 | **Turn off optimisation for one file** | Hot-Deoptimize | One command makes a file easy to debug in the running program, and another puts it back. | M, after 14 | done: `hcc deoptimize FILE` and `hcc optimize FILE`. On macOS with `-O3`, a file with several statics needs `-mno-global-merge`. Copies of the file's functions inside of other files stay optimised. With clang, a file with a static number that only has two values is refused |
| 16 | **Several processes** | Multi-process editing | One save patches client and server together. | M | done for programs that share one `hcc`, for forked processes, for all instances that a script starts, and with `-children` for those that the program starts itself, see [the manual](processes.md). Missing: another program that a program starts, and instances that are started without `hcc`. hotcraft names those that run the same executable |
| 17 | **VS Code** | Visual Studio and Rider support | Errors show in the editor, with buttons for restart and "what is patched". | M | done, not published: [the extension](../editors/vscode), and [`hcc watch`](protocol.md) for other editors |
| 18 | **Linux on ARM** | – | The test suite passes on Linux arm64. | M | done: the whole suite runs on a real ARM machine with gcc and clang, see [the results](spike-results.md#linux-arm64) |

## Step 3: what Live++ doesn't have

- *Done.* **Change a loop while it runs,** without a restart. Live++ says its way of
  patching can't do this. [What moves and what doesn't](spike-results.md#functions-that-never-return).
  With clang on arm64, hcc can't move the variables of a running call.
- *Done, on Linux and macOS. An attached program also waits after a crash.*
  **`hcc attach PID`** for programs that are already running. Live++ needs its
  agent in the program, so this isn't needed to match it.
- *Not started, and only worth it if someone misses it.* **Go on after hcc was killed.**
  Today a new hcc refuses a program that another one patched. It could take over with a
  journal: before each change, hcc writes down the object files, what went into the patch,
  the place in the pool, and each answer of the agent. A new hcc does the same work again
  from that instead of asking the compiler and the program, then compares every jump and
  all code in the pool byte by byte, and refuses if anything differs, the last entry isn't
  finished, or hcc or the build is another one. The price: the object files of the whole
  program stay on disk, linking must give the same result twice (`resolve` and `same` in
  `internal/link` walk maps in random order today), and every feature that keeps something
  in hcc's memory needs its own entries. Untried: attaching while a thread runs patched
  code, and macOS.
- *Done.* **"What ran?"** Press a button in your
  program, see which of your functions ran, and edit one.
- *Done.* **Start before the build ends:** run one
  test as soon as the files it needs are compiled. `hcc test FILE`, for Ninja and
  Makefiles from CMake;
  [numbers and limits](spike-results.md#one-test-before-the-build-ends).
- *Done.* **`hcc try doom`:** one command fetches,
  builds and starts a famous program, ready to edit. Another one is a new entry
  in `internal/try/programs.go`.

**Open: new initial values on a Mac.** `TestInitialPointers` and `TestGlobalsFromSettled` fail
there, as hcc keeps the old value. In the first, `main` passes the arguments of `printf` on the
stack through another register (`mov x9, sp`) and saves that one in its frame. hcc then assumes
that somebody may read the address of the table from the frame: see `lends` in
`internal/code/loads.go`. For the second, the cause isn't known yet.

## Step 4: Windows, after all the rest

*Not started.* This begins when everything above is done, except what says that it is only
worth it if someone misses it. Windows has Live++, the Hot Reload of Visual Studio and blink
already, so hotcraft helps more on Linux and macOS first. What it would bring there: a free
tool that needs no change to the program and refuses what isn't safe.

Watching files, the settings, the messages, the editor extension and `hcc mcp` can mostly
stay. What reads object files or touches the running program has to be written again. It
starts with x86-64 and debug builds.

| # | Part | Done when | Size |
|---|---|---|---|
| 19 | **An experiment** | One function of a running program is replaced, once built with Microsoft's compiler and once with clang-cl. Then it is clear how hard the rest is, which of the two comes first, and whether to go on. | S |
| 20 | **Object files and debug info** | hcc reads COFF, PE and PDB, and refuses a changed struct as it does on Linux. | L |
| 21 | **The agent** | It gets into a program without a change to it, stops the threads, and puts in new code. | L |
| 22 | **The build** | hcc knows the compile commands of CMake with Ninja, and of a Visual Studio project. | M |
| 23 | **Trust** | The end-to-end tests pass on Windows in CI, and ordinary edits of real programs, as in 4, are never wrongly called "patched". | L |
| 24 | **The other features** | Crash, fix, continue; restart; `hcc attach`; breakpoints in Visual Studio. One at a time. | L |
| 25 | **Release** | A download for Windows, and install steps. | S |

## Not planned

- **Consoles.** They need contracts with their makers.
- **Editing over a network,** until someone asks for it.
- **An app with its own window.** The terminal and the editor are enough.

## Beyond the list

What other tools have too, found when hotcraft was compared with them.

| Feature | Done when | State |
|---|---|---|
| **Settings file** | A project has a `hotcraft.json` with the program, the build and more, and `hcc run` alone starts it. Flags win, and a misspelled setting is an error. | done, see [settings.md](settings.md). It can't name another compiler or map paths of a build on another machine |
| **`hcc doctor` and `hcc report`** | `doctor` names what keeps hcc from working, each with a fix. `report` puts versions, commands and messages into one file, and sends nothing. `-v` shows the compile commands. | done |
| **Tell others what happened** | After a save was patched, was refused or didn't compile, and after a restart, `-on-patch CMD` runs a command with the result, and `-notify` shows a notification. | done |
| **Papers** | A changelog, how to report a security problem, how to uninstall, and a test for "sends nothing anywhere". | done. The network test needs Linux, and leaves out `attach`, `test`, `watch`, `mcp` and `ran`. Private vulnerability reports are turned on |
| **Very large projects** | With 5,000 sources, hcc uses under 1% of a core while idle and sees a save as fast as before. Looking at 8,000 files all the time took 18%. Start, load, save times and memory are measured. | done on Linux. On a Mac a save is seen as fast, but the idle load with 5,000 sources is 1.2%. [Numbers](spike-results.md#large-projects), measured by hand. `TestLarge` has 8,000 headers and allows 3%, as other tests make files in the same `/tmp`: in four full runs it saw 0.6 to 1.0%. It only logs how long a save takes |
| **Choose when to patch** | `-manual`, `hcc pause`, `hcc patch` and `hcc resume`: ten files saved while hcc is paused become one patch, a save that is undone is no change, and nothing restarts by itself. | done, also for `hcc attach` and `hcc test`, and in the VS Code extension |
| **Coding agents** | `hcc mcp` tells an agent which programs run, patches, waits for the result of a save with the place of each mistake, restarts, and says what ran and what the program printed. It starts no other commands. | done, see [protocol.md](protocol.md#for-coding-agents). Output can only be read if it goes to a file. Tested with a small client, not with real agents |
| **Manual** | One page each for set-up by build system, what can be patched, every refusal and what to do, debugger and containers. The examples run in tests, and a test compares the manual with the program. | done, see [the manual](README.md). CI runs the examples for the build systems except Bazel (by hand), the first steps and the recipes. Those on other pages have no test. hcc hasn't run on WSL or with Podman |
| **Recipes** | Small projects for the well-known libraries, each with edits that a test makes. | done for SDL3, raylib, Dear ImGui with GLFW, Qt 6 and GTK 4, see [recipes](recipes.md). CI only runs SDL3, the others are run by hand: raylib and Dear ImGui are downloads (`HOTCRAFT_TRY=1`), and Qt and GTK many packages. All five also pass on a Mac. Missing: Godot. Unreal on Linux needs an experiment first |
| **Long sessions** | After 1,000 saves, hcc uses no more memory and disk than after 100. When the program's memory for new code is full, hcc takes more of it, also for a library. It warns at 80%, and `hcc status` shows the use. | done. A jump only reaches 128 MiB on a Mac |
| **Quick undo** | An undo, or a switch back to another branch, goes live without a compile. | done |
| **Start scripts** | `hcc run -exe PROGRAM -- SCRIPT` edits the program that a script starts, and again each time that the script starts it. All else that the script runs stays alone. | done. A restart runs the whole script again |
| **hcc is killed** | From any moment, the program goes on, and no patch is there by half. The next hcc says what was patched. | done. [Moment by moment](spike-results.md#when-hotcraft-is-killed), with two short gaps that are left |
| **Stop and time out a compile** | Ctrl-C, SIGTERM and SIGHUP end hcc within a second, with every compiler and build that it started. A newer save stops the compile of the older one, and so does a restart that you ask for. A compile that hangs is stopped after 10 minutes, or as `compile_limit` says, and hcc names the file. | done. The tests allow 3 s: in four full runs on Linux, 74 stops took 0.6 s at most and half of them under 0.1 s, but on an overloaded machine two ends of `hcc attach` took 1.4 and 2.4 s. A newer save doesn't stop your own build: it runs again afterwards. On a very busy Mac, the end can take longer while hcc deletes its temporary files. [What can take longer](spike-results.md#known-limits) |
| **Precompiled headers** of the project | A project with CMake's `target_precompile_headers` starts and takes an edit, no slower than its own build. An edit to a header inside goes live or is refused. | done, with CMake, Meson and plain commands. No test measures "no slower" |
| **Unity builds** with several targets | Edits go live in each, and statics with the same name keep their values. | done. If only bodies of plain functions changed, [a save compiles only that source's part](spike-results.md#parts-of-unity-files) of the unity file. Not in optimised files or with sanitizers |
| **Sanitizers** | Programs with the address, undefined behaviour and thread sanitizers start, take an edit, and report a mistake in patched code. hotcraft is never silent when the program ends at once. | done |
| **Names in profiles and reports** | `perf report` and the reports of sanitizers name a patched function. | done on Linux, without the line in the file. CI has no `perf`: `TestPerf` is run by hand. Some sanitizers show the name only as that of a file. A sanitizer in a fork doesn't know functions that were patched after the `fork`. Nothing on macOS, where `sample`, Instruments and sanitizers don't name patched functions |
| **C++20 modules** | hotcraft never writes into the build folder. An edit to something that a module exports reaches all importers, or is refused. | done for named modules, with gcc and clang, and on macOS with Apple's clang. Header units aren't supported |
| **Spaces** in `CC` and in the cache folder's path | hotcraft starts with `CC="ccache gcc"` and with a space in the path. | done. If `TMPDIR` has a space too, hotcraft asks for another |
| **Odd names of folders** | Edits, breakpoints, `hcc ran` and crash reports work if the project's folder or `TMPDIR` has a space, a comma, a `#`, a `=` or a quote in its name. | done. With clang and a `=` in `TMPDIR`, [saves take longer](commands.md#environment-variables). |
