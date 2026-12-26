<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# Backlog: from prototype to Live++ alternative

[Live++](https://liveplusplus.tech/) is the tool to measure against. It runs on
Windows, Xbox and PlayStation. Linux is
["under investigation"](https://liveplusplus.tech/roadmap.html) there, and macOS
isn't mentioned. So the goal is: **what Live++ does, for Linux and macOS,
without changing your program.**

Sizes compare with work that is already done. **S** is like the check for
optimised builds, **M** like automatic restart, **L** is several of those.

"State" says how far each item is, and what is missing.

## Where hotcraft stands

Compared with Live++'s [documentation](https://liveplusplus.tech/docs/documentation.html),
version 2.11.5, on 25 December 2026.

| | Live++ | hotcraft today |
|---|---|---|
| Change functions while the program runs, state kept | ✅ | ✅ |
| Headers, new functions, constants | ✅ | ✅ |
| Program needs no change | ❌ a few lines of code and build options | ✅ |
| Unsafe changes are refused before anything is patched | not in its documentation | ✅ |
| Restart with the changes | ✅ when you ask, without linking | ✅ when you ask or by itself, without a build in most cases |
| Shared libraries | ✅ | ✅ also those loaded later |
| Breakpoints in patched code | ✅ | ✅ gdb and lldb |
| Fix a crash and go on | ✅ | ✅ or starts again, if going on isn't safe |
| Optimised builds | ✅ | 🟡 refuses more saves than in a debug build |
| Turn optimisation off for one file | ✅ | ✅ |
| Changed structs | 🟡 with hooks you write | 🟡 with hooks you write |
| New globals with a constructor | 🟡 not with Clang | 🟡 restarts if they use the program's other variables |
| Choose the moment of the patch | ✅ | ✅ with an optional header |
| Several processes, other machines | ✅ | 🟡 on this machine |
| Unity builds | ✅ | ✅ |
| Visual Studio, Rider | ✅ | 🟡 an extension for VS Code, and any editor without one |
| Code in a function that never returns | ❌ | 🟡 most edits of a loop; otherwise restarts with `-build`, or says so |

## Step 1: a first version people can use

After this, hotcraft is an honest alternative for debug builds.

| # | Feature | Why | Done when | Size | State |
|---|---|---|---|---|---|
| 1 | **Loops in `main`** | Small programs, raylib's first example among them, have their loop there. A newcomer edits it and nothing happens. | With `-build`, the program restarts by itself when the changed function never returns. | S | done |
| 2 | **Fast start** | Every file is compiled once at the start: 5 to 7 s for btop on a Mac, 52 s in CI. | Watching starts within a second or two, from the object files of your own build. | M | partly done: watching starts at once, on Linux. But hotcraft then compiles every file in the background instead of using your object files ([why](spike-results.md#fast-start)), and a save before that is done waits for it, unless it only changes function bodies in one source file. Missing: a run on a Mac |
| 3 | **No `compile_commands.json` needed** | Projects with a plain Makefile, such as Redis, don't have one. | hotcraft records the commands while `-build` runs. | M | done on Linux, not run on a Mac yet |
| 4 | **Six real programs** | It decides whether hotcraft can be trusted. | 20 ordinary edits each on Doom, Redis, OpenTTD, Dear ImGui, tmux and SQLite, on both systems: never a wrong "patched", and at least 80% of function edits go live. | M | partly done: [the test](real-programs.md) is there, `go run ./tools/realworld`. Missing: its results for all six on Linux, and a run on a Mac |
| 5 | **A window on Linux** | No program with a window has run there yet. | The demo game takes its three edits on Linux. | S | done |
| 6 | **Shared libraries** | Engines and larger programs are split into them. | An edit in a `.so` or `.dylib` goes live, also if it was loaded later. | L | done on Linux; not run on macOS yet |
| 7 | **Debugger** | Nobody gives up breakpoints. | gdb and lldb stop, step and show variables in patched code. | L | partly done: works on Linux x86-64. Written but not run on macOS. `step` from a caller into a patched function only works in gdb with gcc builds |
| 8 | **Release** | C and C++ developers may not have Go. | Ready-made downloads, a Homebrew package and install steps in the README. The repository is public. | S | partly done: everything is prepared. What is left is for the owner, see [release.md](release.md): decide who may download it (the repository stays private for now), publish, create the Homebrew tap |

## Step 2: what Live++ is known for

| # | Feature | Live++ calls it | Done when | Size | State |
|---|---|---|---|---|---|
| 9 | **Crash, fix, continue** | Hot-Fix | The crashed program waits. You save the fix, and it goes on by running the function again or leaving it. | L, a small experiment first | done on Linux x86-64; written for macOS, but not run there |
| 10 | **Fast restart** | Hot-Restart | A restart takes the patches along and skips the build. A key restarts on demand. | M | done on Linux x86-64; not run on macOS yet, where new thread-locals still need a build. What else needs one is in [spike-results.md](spike-results.md#restart-with-the-changes) |
| 11 | **Fewer refusals** | – | New globals with a constructor, new thread-locals, safe lambda changes and new source files go live. | L, one at a time | New globals with a constructor: done, except those that use variables the program has, and with gcc before 13. New thread-locals: done on x86-64, except in libraries, in optimised files, and a second one with a constructor in the same file; macOS is written, not run. Lambda changes: done. New source files: done, except in libraries. |
| 12 | **Hooks and a safe moment** | Hooks, synchronized agent | A small optional header: run code before and after a patch, and patch only between two frames. | M | done |
| 13 | **Changed structs** | Structural changes | With hooks from 12, a program can carry its objects over to a new layout. | M | done |
| 14 | **Optimised builds** | – | The nine test edits work at `-O2`, or are refused. Never silently without effect. | L | done on Linux x86-64; not run on macOS. An edit that gets into `main()` is refused, and so are `-flto` builds. A type of a function pointer that loses `noexcept` or `noreturn` isn't noticed |
| 15 | **Turn off optimisation for one file** | Hot-Deoptimize | One command makes a file easy to debug in the running program, and another puts it back. | M, after 14 | done on Linux x86-64: `hcc deoptimize FILE` and `hcc optimize FILE`; not run on macOS. Copies of the file's functions inside of other files stay optimised. With clang, a file with a static number that only has two values is refused |
| 16 | **Several processes** | Multi-process editing | One save patches client and server together. | M | done on Linux x86-64 for programs that share one `hcc`, for forked processes, and for all instances that a script starts, see [the manual](processes.md); written for macOS, not run there. Missing: programs that a program starts itself with `exec`, and instances that are started without `hcc`. hotcraft names those that run the same executable. This is on purpose for the first: the agent keeps its variables out of the program's environment, or it would be loaded into everything that the program starts |
| 17 | **VS Code** | Visual Studio and Rider support | Errors show in the editor, with buttons for restart and "what is patched". | M | done, not published: [the extension](../editors/vscode), and [`hcc watch`](protocol.md) for other editors |
| 18 | **Linux on ARM** | – | The test suite passes on Linux arm64. | M | partly done: written, and partly tested in emulation, see [the results](spike-results.md#linux-arm64). Missing: a pass of the whole suite with `tools/linux-arm64.sh`, and any run on a real ARM machine |

## Step 3: what Live++ doesn't have

- *Done.* **Change a loop while it runs,** without a restart. Live++ says its way of
  patching can't do this. [What moves and what doesn't](spike-results.md#functions-that-never-return).
  Missing: new variables with gcc on arm64, and a run on a Mac or on Linux arm64.
- *Partly done: works on Linux x86-64. Missing: a first run on macOS, and Linux arm64,
  where hcc refuses. That needs more than another stub: the kernel decides earlier how an
  interrupted call goes on, a thread can only restore itself through a signal frame, and
  return addresses may be signed. An attached program ends after a crash; 9 isn't there for
  it. To test together once it is there: attached programs with 16.*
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
- *Done on Linux x86-64, not run on macOS.* **"What ran?"** Press a button in your
  program, see which of your functions ran, and edit one.
- *Done on Linux x86-64, not run on macOS.* **Start before the build ends:** run one
  test as soon as the files it needs are compiled. `hcc test FILE`, for Ninja and
  Makefiles from CMake;
  [numbers and limits](spike-results.md#one-test-before-the-build-ends).
- *Done on Linux, not run on a Mac yet.* **`hcc try doom`:** one command fetches,
  builds and starts a famous program, ready to edit. Another one is a new entry
  in `internal/try/programs.go`.

## Not planned

- **Windows.** Live++ is at home there.
- **Consoles.** They need contracts with their makers.
- **Editing over a network,** until someone asks for it.
- **An app with its own window.** The terminal and the editor are enough.

## Beyond the list

What other tools have too, found when hotcraft was compared with them.

| Feature | Done when | State |
|---|---|---|
| **Settings file** | A project has a `hotcraft.json` with the program, the build and more, and `hcc run` alone starts it. Flags win, and a misspelled setting is an error. | done, see [settings.md](settings.md). It can't name another compiler or map paths of a build on another machine |
| **`hcc doctor` and `hcc report`** | `doctor` names what keeps hcc from working, each with a fix. `report` puts versions, commands and messages into one file, and sends nothing. `-v` shows the compile commands. | done on Linux. The checks of a Mac's signatures and programs haven't run on one |
| **Tell others what happened** | After a save was patched, was refused or didn't compile, and after a restart, `-on-patch CMD` runs a command with the result, and `-notify` shows a notification. | done on Linux. `osascript` hasn't run on a Mac |
| **Papers** | A changelog, how to report a security problem, how to uninstall, and a test for "sends nothing anywhere". | done. The network test runs on Linux only. Private vulnerability reports have to be turned on by the owner, once the repository is public |
| **Very large projects** | With 5,000 sources, hcc uses under 1% of a core while idle and sees a save as fast as before. Looking at 8,000 files all the time took 18%. Start, load, save times and memory are measured. | done on Linux, not run on a Mac yet. [Numbers](spike-results.md#large-projects) |
| **Choose when to patch** | `-manual`, `hcc pause`, `hcc patch` and `hcc resume`: ten files saved while hcc is paused become one patch, a save that is undone is no change, and nothing restarts by itself. | done, also for `hcc attach` and `hcc test`, and in the VS Code extension. Not run on a Mac yet |
| **Coding agents** | `hcc mcp` tells an agent which programs run, patches, waits for the result of a save with the place of each mistake, restarts, and says what ran and what the program printed. It starts no other commands. | done, see [protocol.md](protocol.md#for-coding-agents). Output can only be read if it goes to a file. Tested with a small client, not with real agents, and not run on a Mac yet |
| **Manual** | One page each for set-up by build system, what can be patched, every refusal and what to do, debugger and containers. The examples run in tests, and a test compares the manual with the program. | done, see [the manual](README.md). hcc hasn't run on WSL or with Podman |
| **Recipes** | Small projects for the well-known libraries, each with edits that a test makes. | done for SDL3, raylib, Dear ImGui with GLFW, Qt 6 and GTK 4, see [recipes](recipes.md). Not run on a Mac. Missing: Godot. Unreal on Linux needs an experiment first |
| **Long sessions** | After 1,000 saves, hcc uses no more memory and disk than after 100. When the program's memory for new code is full, hcc takes more of it, also for a library. It warns at 80%, and `hcc status` shows the use. | done on Linux x86-64, not run on a Mac. A jump only reaches 128 MiB there |
| **Quick undo** | An undo, or a switch back to another branch, goes live without a compile. | done on Linux, not run on a Mac |
| **Start scripts** | `hcc run -exe PROGRAM -- SCRIPT` edits the program that a script starts, and again each time that the script starts it. All else that the script runs stays alone. | done on Linux x86-64, not run on a Mac yet. A restart runs the whole script again |
| **hcc is killed** | From any moment, the program goes on, and no patch is there by half. The next hcc says what was patched. | done on Linux x86-64, not run on a Mac yet. [Moment by moment](spike-results.md#when-hotcraft-is-killed), with two short gaps that are left |
| **Stop and time out a compile** | Ctrl-C, SIGTERM and SIGHUP end hcc within a second, with every compiler and build that it started. A newer save stops the compile of the older one, and so does a restart that you ask for. A compile that hangs is stopped after 10 minutes, or as `compile_limit` says, and hcc names the file. | done on Linux, not run on a Mac yet. A newer save doesn't stop your own build: it runs again afterwards. `TestStopWaiting`, where another build is at work in the folder, hasn't run on a Mac either. [What can take longer](spike-results.md#known-limits) |
| **Precompiled headers** of the project | A project with CMake's `target_precompile_headers` starts and takes an edit, no slower than its own build. An edit to a header inside goes live or is refused. | done on Linux, with CMake, Meson and plain commands. Not run on a Mac yet |
| **Unity builds** with several targets | Edits go live in each, and statics with the same name keep their values. | done on Linux. A save takes as long as the project's own compile of that file, so hotcraft doesn't split it |
| **Sanitizers** | Programs with the address, undefined behaviour and thread sanitizers start, take an edit, and report a mistake in patched code. hotcraft is never silent when the program ends at once. | done on Linux. Not run on a Mac yet |
| **Names in profiles and reports** | `perf report` and the reports of sanitizers name a patched function. | done on Linux, without the line in the file. Some sanitizers show the name only as that of a file. A sanitizer in a fork doesn't know functions that were patched after the `fork`. Nothing on macOS, which doesn't run code from an unsigned file |
| **C++20 modules** | hotcraft never writes into the build folder. An edit to something that a module exports reaches all importers, or is refused. | done on Linux for named modules, with gcc and clang. Header units aren't supported. Not run on a Mac yet |
| **Spaces** in `CC` and in the cache folder's path | hotcraft starts with `CC="ccache gcc"` and with a space in the path. | done on Linux. If `TMPDIR` has a space too, hotcraft asks for another. Not run on a Mac yet |
| **Odd names of folders** | Edits, breakpoints, `hcc ran` and crash reports work if the project's folder or `TMPDIR` has a space, a comma, a `#`, a `=` or a quote in its name. | done on Linux. With clang and a `=` in `TMPDIR`, [saves take longer](commands.md#environment-variables). `TestOddFolders` hasn't run on a Mac yet |
