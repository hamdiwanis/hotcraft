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
| Restart with the changes | ✅ when you ask, without linking | 🟡 by itself, but after your whole build |
| Shared libraries | ✅ | ✅ also those loaded later |
| Breakpoints in patched code | ✅ | ✅ gdb and lldb |
| Fix a crash and go on | ✅ | ❌ starts the program again |
| Optimised builds | ✅ | 🟡 refuses more saves than in a debug build |
| Turn optimisation off for one file | ✅ | ✅ |
| Changed structs | 🟡 with hooks you write | 🟡 with hooks you write |
| New globals with a constructor | 🟡 not with Clang | 🟡 restarts if they use the program's other variables |
| Choose the moment of the patch | ✅ | ✅ with an optional header |
| Several processes, other machines | ✅ | ❌ |
| Unity builds | ✅ | not tried |
| Visual Studio, Rider | ✅ | ❌ any editor, no plug-in |
| Code in a function that never returns | ❌ | ❌ says so |

## Step 1: a first version people can use

After this, hotcraft is an honest alternative for debug builds.

| # | Feature | Why | Done when | Size | State |
|---|---|---|---|---|---|
| 1 | **Loops in `main`** | Small programs, raylib's first example among them, have their loop there. A newcomer edits it and nothing happens. | With `-build`, the program restarts by itself when the changed function never returns. | S | to do |
| 2 | **Fast start** | Every file is compiled once at the start: 5 to 7 s for btop on a Mac, 52 s in CI. | Watching starts within a second or two, from the object files of your own build. | M | to do |
| 3 | **No `compile_commands.json` needed** | Projects with a plain Makefile, such as Redis, don't have one. | hotcraft records the commands while `-build` runs. | M | done on Linux, not run on a Mac yet |
| 4 | **Six real programs** | It decides whether hotcraft can be trusted. | 20 ordinary edits each on Doom, Redis, OpenTTD, Dear ImGui, tmux and SQLite, on both systems: never a wrong "patched", and at least 80% of function edits go live. | M | to do |
| 5 | **A window on Linux** | No program with a window has run there yet. | The demo game takes its three edits on Linux. | S | to do |
| 6 | **Shared libraries** | Engines and larger programs are split into them. | An edit in a `.so` or `.dylib` goes live, also if it was loaded later. | L | done on Linux; not run on macOS yet |
| 7 | **Debugger** | Nobody gives up breakpoints. | gdb and lldb stop, step and show variables in patched code. | L | partly done: works on Linux x86-64. Written but not run on macOS. `step` from a caller into a patched function only works in gdb with gcc builds |
| 8 | **Release** | C and C++ developers may not have Go. | Ready-made downloads, a Homebrew package and install steps in the README. The repository is public. | S | partly done: everything is prepared. What is left is for the owner, see [release.md](release.md): decide who may download it (the repository stays private for now), publish, create the Homebrew tap |

## Step 2: what Live++ is known for

| # | Feature | Live++ calls it | Done when | Size | State |
|---|---|---|---|---|---|
| 9 | **Crash, fix, continue** | Hot-Fix | The crashed program waits. You save the fix, and it goes on by running the function again or leaving it. | L, a small experiment first | to do |
| 10 | **Fast restart** | Hot-Restart | A restart takes the patches along and skips the build. A key restarts on demand. | M | to do |
| 11 | **Fewer refusals** | – | New globals with a constructor, new thread-locals, safe lambda changes and new source files go live. | L, one at a time | New globals with a constructor: done, except those that use variables the program has, and with gcc before 13. New thread-locals: done on x86-64, except in libraries, in optimised files, and a second one with a constructor in the same file; macOS is written, not run. Lambda changes: done. New source files: done, except in libraries. |
| 12 | **Hooks and a safe moment** | Hooks, synchronized agent | A small optional header: run code before and after a patch, and patch only between two frames. | M | done |
| 13 | **Changed structs** | Structural changes | With hooks from 12, a program can carry its objects over to a new layout. | M | done |
| 14 | **Optimised builds** | – | The nine test edits work at `-O2`, or are refused. Never silently without effect. | L | done on Linux x86-64; not run on macOS. An edit that gets into `main()` is refused, and so are `-flto` builds |
| 15 | **Turn off optimisation for one file** | Hot-Deoptimize | One command makes a file easy to debug in the running program, and another puts it back. | M, after 14 | done on Linux x86-64: `hcc deoptimize FILE` and `hcc optimize FILE`; not run on macOS. Copies of the file's functions inside of other files stay optimised. With clang, a file with a static number that only has two values is refused |
| 16 | **Several processes** | Multi-process editing | One save patches client and server together. | M | to do |
| 17 | **VS Code** | Visual Studio and Rider support | Errors show in the editor, with buttons for restart and "what is patched". | M | partly done: hcc sends events with compile errors to editors, and `hcc status`, `hcc restart` and Ctrl-\ work. The extension is missing |
| 18 | **Linux on ARM** | – | The test suite passes on Linux arm64. | M | partly done: written, and partly tested in emulation, see [the results](spike-results.md#linux-arm64). Missing: a pass of the whole suite with `tools/linux-arm64.sh`, and any run on a real ARM machine |

## Step 3: what Live++ doesn't have

- *To do.* **Change a loop while it runs,** without a restart. Live++ says its way of
  patching can't do this.
- *Partly done: works on Linux x86-64. Missing: a first run on macOS, and Linux arm64,
  where hcc refuses. That needs more than another stub: the kernel decides earlier how an
  interrupted call goes on, a thread can only restore itself through a signal frame, and
  return addresses may be signed. To test together once they are there: attached programs
  with 9 (a crash, and hcc ending while the program waits for the fix), 10 and 16 (hcc must
  not restart a program that it didn't start).*
  **`hcc attach PID`** for programs that are already running. Live++ needs its
  agent in the program, so this isn't needed to match it.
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
