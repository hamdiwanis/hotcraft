<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# Spike results (2026-12-23)

**Verdict: go for `hcc run`.** An unmodified C or C++ debug build can be
patched while it runs, on macOS arm64 and Linux x86-64, with its state kept.
Attaching to a program that is already running works on Linux x86-64. On macOS
it is written but has never run.

| # | Criterion | macOS arm64 (clang) | Linux x86-64 (gcc 12 and 15, clang 21) |
|---|---|---|---|
| 1 | Edited function goes live; same PID, state kept | ✅ | ✅ |
| 2 | Statics, same-named statics, thread-locals, globals | ✅ | ✅ |
| 3 | Virtual calls, function pointers, exceptions | ✅ | ✅ |
| 4 | New functions, globals, templates, libc calls | ✅ | ✅ |
| 5 | Layout and vtable changes refused before patching | ✅ | ✅ |
| 6 | 64 functions swapped at once under 8 threads | ✅ 5,000 swaps | ✅ about 2,500 swaps per run, 9 runs per compiler |
| 7 | Save to live under 1 s | ✅ | ✅ mostly; 18 of 850 C++ saves took 1.0–1.7 s |
| 8 | Same on Linux x86-64 | – | ✅ real Intel and AMD hardware |
| 9 | Attach to a running program | ⏳ written, not tried | ✅ on one machine, with gcc 13 and clang 18 |

Where the time goes: linking takes about 1 ms and the program stands still
for 50–100 µs (about 0.7 ms for 64 functions). The rest is the compiler: about
75 ms for a file without C++ headers, 350–900 ms for one that includes
`<functional>`, `<thread>` and `<vector>`.

**Real x86-64.** The first runs were emulated by Rosetta on a Mac. The suite
now passes in CI on real Intel and AMD machines, with gcc 15, clang 21 and
glibc 2.43. Those machines have only 2 cores, so the 8 threads take turns more
than they run at the same moment. A machine with more cores would be a harder
test of the thread cases.

Save to live there, while other tests compiled at the same time: 18–190 ms for
C files; for C++ files typically 0.2 s, at worst 1.3 s with gcc and 1.7 s with
clang.

**Pausing threads on Linux.** hotcraft stops them from outside with `ptrace`:

| | `ptrace` | signals (fallback) |
|---|---|---|
| 64 functions, 8 busy threads | 1.6–2.0 ms on average, 27 ms at worst | 6.1–6.8 ms, 29 ms |
| 1 function, about 20 threads that wait, start and end | 0.5–0.8 ms, 5 ms | 0.8–1.2 ms, 10 ms |
| Waiting calls that return early | none | after every patch |
| A thread that blocks all signals | patched | refused |

`TestWaiting` and `TestWaitingFlips` check this with threads waiting in ten
kinds of system calls, and that no signal gets lost.

**Attaching on Linux.** `hcc attach` stops the program with `ptrace` and borrows
one of its threads for a moment. That thread starts a new one, which loads the
agent. Loading a library takes locks, so the borrowed thread never does it
itself.

- hotcraft only borrows a thread that it can place exactly: in the program's own
  code, or waiting in a system call. A thread inside `malloc`, the loader or a
  signal handler may have left data half changed. If there is no safe thread for
  10 s, hotcraft gives up and changes nothing.
- The thread gets its registers, signal mask and system call back. Signals that
  came meanwhile are sent again.
- The agent comes as an open file, not as a path, and talks over a socket that
  only hotcraft has. So `sudo hcc attach` works for another user's program.
- If hotcraft is killed halfway, the borrowed thread finds its own way back.

Each of these has a test: 50 attachments to a thread that checks its registers,
50 programs that allocate, load libraries and start threads all the time, each
thread of a program that waits in all kinds of system calls, and hotcraft killed
at 30 random moments. On a very busy machine, the worst of those 50 programs
stood still for 0.3 s.

## What we learned

1. **No debugger rights are needed.** `DYLD_INSERT_LIBRARIES` and `LD_PRELOAD`
   load the agent into a normal debug build. On macOS that works with
   Developer mode off. It can't work for statically linked programs or ones
   signed with the hardened runtime.
2. **The agent's memory lands next to the program.** On macOS, 2–6 MiB away in
   25 of 25 starts, so one 4-byte branch reaches it. Loaded late into a
   program with a 1.5 GB heap, it was about 80 MiB away: still in reach of the
   128 MiB branch, which is good news for attaching.
3. **Linking outside the program works well.** hotcraft reads the program's
   own symbol table, so unexported statics resolve to the live copy. The
   agent needs no parsing and makes no decisions.
4. **Apple's clang emits no DWARF unwind tables on arm64**, even when asked.
   hotcraft translates the compact entries, so exceptions pass through
   patched code.
5. **A compiler may change a function you didn't touch.** At `-O0`, clang
   swapped two stack slots in `main` after an edit elsewhere in the file. The
   patch is harmless, but the message names an extra function.

## Bugs the tests found (all fixed)

- **Lambdas:** adding one before another renumbers them, and an existing
  `std::function` then ran the wrong body: it returned -32616578 instead of
  612. Lambdas are told apart by their code now, whatever their number.
- **Structs without a name of their own,** `typedef struct { … } Point;` as in
  much C code: a new field was patched in, and the objects the program had were
  too small for it. It's refused now, as for other structs.
- **Linux, threads that block all signals:** the patch hung. They are paused
  with `ptrace` now, which works.
- **Linux, late stop signals:** a thread that got its signal after the stop
  was over waited forever. Signals now carry the number of their stop.
- **Linux, a thread that ends during a stop** froze the program for 1 s when
  threads were paused with signals. It is noticed within about 1 ms now.
- **Ctrl-C didn't reach the program:** it inherited hotcraft's own setting to
  ignore it.
- **Slow saves:** many editors empty a file before writing it. If the text took
  over 10 ms to follow, hotcraft compiled the empty file and reported an error
  or "no function changed". It now waits, and starts over if a file changes
  during the compile. One CI run failed this way several times. That slow saves
  caused it is likely, not proven: they do happen there (up to 38 ms), but the
  old version didn't fail again in 54 more tests.

A related risk was fixed before it showed up: gcc numbers the statics of C
functions (`n.0`, `n.1`) in an order an edit can change, which could have lost
their values. They are now identified by the function that uses them.

- **macOS, a program built without `-g`:** static variables started again from
  their initial value after a patch, without a word, because hotcraft took them
  for new ones. In btop's release build that ended the program. A patch that
  needs a variable hotcraft can't find is refused now. See
  [Optimised builds](#optimised-builds-and-builds-without--g).

## Trying it on btop

[btop](https://github.com/aristocratos/btop) 1.4.8 is a C++23 system monitor
with threads, templates, lambdas and many global objects. It was built in debug
mode, without changing it, and edited while it ran.

On an Apple silicon Mac, a 14-step session went as it should twice, each time in
one process:

- **Patched:** text and strings, a helper in another file, two files in one
  save, an inline function in a header, a lambda's body, a new function with a
  new static, and the data collector on another thread.
- **Refused, with the reason:** a compile error, a lambda added before another,
  and a new field in a struct. The next edit was patched again.
- **Save to live:** 1.5 to 4.1 s, usually a little over 2 s. Nearly all of it is the
  compiler: these files take that long to build without hotcraft too. The
  program itself stood still for 0.06 to 1.8 ms.

On real Linux x86-64 with gcc 15 the same session goes as it should too. At
first 3 of the 14 steps were refused; the causes are below. The CI machine has 2
cores, so a save took 5.0 to 11.5 s, and 45 s for the header, which most files
include. The program stood still for 0.15 to 0.27 ms. The debug build made with
clang 21 crashes there at the start, also without hotcraft, so it couldn't be
tried.

Starting takes a while in a project of this size, because hotcraft compiles
every file once: 5 to 7 s on the Mac, 52 s on the CI machine.

What it brought up:

- **Most edits were refused** because "code that runs at startup changed". A
  new string renumbers the functions that set up global objects. They are
  compared by content now, also through gcc's tables of string addresses.
- **gcc, functions nobody touched were patched, or startup code looked
  changed:** the fmt library sets an `optimize` pragma, after which gcc names
  string sections after a function. They were compared as a whole; now each
  string counts by itself. Editing a lambda's body in btop still patches 12
  functions with gcc, against 1 on macOS. That is harmless, and not looked into.
- **"The program has no ___dso_handle"** (macOS) and **"no atexit"** (Linux):
  edits to functions with a static that is destroyed at exit, and any use of a
  hidden symbol, were refused.
- **Functions nobody touched were patched,** because compilers emit slightly
  different copies of an inline function per file.
- **"Patched", but nothing changed on screen:** a main loop never returns, so
  it keeps running its old code. hotcraft now says so a second after the patch.
  With clang on Linux the hint didn't appear at first: most likely an old return
  address left on the stack ended the search. Since that is handled, it does.
- **Messages drew over the program's screen:** `-log FILE` writes them to a
  file.

## Faster saves

Most of a save's wait is the compiler, and a large part of that is reading
headers. hotcraft now has the includes at the top of a source precompiled. Four
of btop's files, compiled both ways in turn on an Apple silicon Mac, best of 4:

| File | Before | Now |
|---|---|---|
| `btop_draw.cpp` | 2.0 s | 1.3 s |
| `btop_tools.cpp` | 1.4 s | 0.65 s |
| `btop_collect.cpp` | 2.2 s | 1.5 s |
| `btop.cpp` | 1.9 s | 1.1 s |

The rest is mostly code for some 4,000 library functions that end up in each
file.

On real Linux x86-64, the small test programs compile in about 0.34 s instead of
0.69 s with gcc 15, and in 0.17 s instead of 0.48 s with clang 21. Those are
medians of about 40 saves each in CI, not the same edits side by side. btop
hasn't been tried there with precompiled headers.

How it works:

- hotcraft prepares it in the background, at a low priority: at the start for
  the source that changed last, and for others after their first save. That
  takes 2 to 4 s per file in btop, and saves in the meantime take the normal
  compile.
- **It is checked before it's used.** The file is compiled both ways, and all
  functions, startup code and type layouts have to match. All 14 of btop's files
  pass. clang orders functions differently this way, and may lay out a
  function's stack differently or keep an exception handler that can't run;
  those count as equal if they call and use the same things.
- If the fast compile fails, the normal one runs too and has the last word. So
  a mistake is reported a little later than before, but it's always a real one.
- When a header or the list of includes changes, that save takes the normal
  compile, and the header is precompiled again. Editing a header is therefore
  not faster.
- The precompiled headers take about 30 MB per file in btop, in the temporary
  folder, and at most 1 GB. They are deleted at the end, or by the next run if
  hotcraft was killed.

## Automatic restart

With `-build CMD`, a change that can't be patched leads to a restart, so every
save that builds ends up running. Tried on btop on an Apple silicon Mac, with
`ninja -C build`:

| Save | Running after | Of that, the build |
|---|---|---|
| New field in a struct in a shared header | about 11 s | 4.5 s |
| New lambda in `btop_draw.cpp` | about 4.5 s | 2.5 s |
| Fix after a crash | 2.9 s | 2.5 s |

- The rest is mostly hotcraft compiling the changed files first, to find out
  that it can't patch them. It uses those results again for the new build, so
  reading that takes about 0.1 s.
- The program runs until the new build is ready. If the build fails, it goes
  on with its old code, and the next save tries again with both changes.
- It gets SIGTERM and 3 seconds to end, then SIGKILL. The terminal's mode is
  put back: btop doesn't handle SIGTERM and would leave it without echo.
- If a file is saved during the build, hotcraft builds again.
- After a crash (SIGSEGV, SIGABRT and the like), hotcraft waits for the next
  save, then builds and starts the program. If the program ends in any other
  way, so does hotcraft.

The restart tests also pass on real Linux x86-64 with gcc 15 and clang 21. There,
stopping the old test program and starting the new one takes about 5 ms; on the
Mac it's 0.2 to 0.3 s. btop hasn't been restarted on Linux.

**On demand.** `hcc restart` and Ctrl-\ restart without a save. Without
`-build`, the same program starts again without its patches. The next save brings
them back, except those of a file with a change that was refused.

`hcc status` and `hcc restart` reach the running hcc through a Unix socket, one
JSON object per line, in a folder that only the user can enter. Editors can use
it too: `{"cmd":"watch"}` gives the status and then an event for everything that
happens, with the file, line and column of compile errors.
[internal/control](../internal/control/server.go) has the fields. A request waits
while a save compiles, but not during a build.

**A build can miss a save.** If a file is saved while the build compiles it, its
object file is newer than the save but has the old code, and `make` leaves it at
that. The `make` that comes with macOS also misses a save in the same second as
the last build. hotcraft would then have run old code and taken it for new. Now
it deletes the object files of such sources and builds again.

This also fixed a mistake in plain patching: when two files were saved together
and one didn't compile, the other's change was lost until it was saved again.

## New source files

A file that is added while the program runs goes live when something calls it.
From then on it is like the others: its saves are patched, its headers watched,
and its variables keep their values.

- **With `compile_commands.json` up to date:** hotcraft reads the file again when
  it changes, and takes over new files, removed ones and changed options. New
  options that only change what the code says (`-D`, `-I`, warnings) are patched
  like an edit. All others, such as `-O2` or `-std=`, need a restart.
- **Without:** if a save uses a function that nothing has, hotcraft looks for it
  in files next to the known ones that are new, or were saved, since the program
  was built. It does the same if it recorded the commands of the build, and in a
  program that `hcc attach` took over. It compiles them with the options of the
  nearest source in the same language, and says which. Exactly one file has to
  define the function. A file that also defines something the program has, such as
  a test with its own `main`, doesn't count. A file that the build has, but the
  program was built without, is taken in the same way.
- **In any order:** if the caller is saved first, it is patched as soon as the
  new header and source are there. Other files can be patched meanwhile.
- **Functions that move** to another file, also with `git mv`, keep their address,
  their static variables and their lambdas, and may change in the same save. So
  does a function or variable that isn't `static` anymore, or is now. A global
  with a constructor isn't set up again. gcc has one function that sets up all of
  a file's globals, so there only the whole file can move, not some of these.
  If both files have a static variable or function of the same name, the moved
  function uses that of its new file, as in a new build.
  Functions of optimised files can't move.
- **A copy in a second file** is refused until the first one is gone. Then it
  takes effect without another save.
- **A struct that no file uses anymore** is remembered, because the program may
  still have objects of it. If it comes back with another layout, that is
  refused.
- **Globals with a constructor, thread-locals and lambdas** in a new file work as
  in the others, with the same limits (see below). With gcc, such a global is
  also refused if the file includes an `inline` one that the program has.
- A new file is refused if it sees a struct in another way than the program does,
  or has a function that the program uses from a library. A function that replaces
  a weak one of the program is patched in.
- A file or function that nothing uses yet isn't loaded, and hotcraft says so
  instead of "patched".

A new file's functions are only loaded when they are needed. So a file that
nothing calls, and that only registers itself at startup, does nothing until a
restart.

## The game

[examples/game](../examples/game) is a platformer in C++ and SDL3, and the first
program with a window that was tried: Metal on an Apple silicon Mac. Saves take
60 to 170 ms once the file's headers are precompiled, and 300 to 550 ms before.
These were all patched while it ran:

- constants at the top of a file, colours, the level's map
- changed rules, new drawing code
- a new struct and a new function with a static `std::vector` in it

A mistake, a new struct field and a crash also went as described above. hotcraft
needed no change for the game itself. Its main loop calls a function for each
frame, as games mostly do: code in `main` itself would keep running as it was.

`docs/demo/make.py` makes the recording in the README from a real run. The game
hasn't been tried on Linux.

## One test, before the build ends

`hcc test FILE` does what the linker does, but before the compiles: starting
with the test, it adds the first file that defines a missing symbol. It knows
what a file defines from the object file of the last build. Then the project's
own Ninja or Makefiles compile the files that are out of date, and the
project's own command links them, with libraries that only have these members.
If the linker misses something, the source that looks most like it is next.

One test file of spdlog, whose tests are a single Catch2 program of 145 files,
after a change to spdlog's central header (gcc, 4 busy cores):

| | Files compiled | CPU time | Until the program was linked |
|---|---|---|---|
| `hcc test -n tests/test_misc.cpp` | 6 | 20 to 22 s | 40 and 127 s |
| `ninja spdlog-utests` | 35 | 100 to 104 s | 203 and 219 s |

Each of the 28 test files of the program gave the same result alone
as in the whole program. With hot reload, a test had run 50 s after such a
change, and 4 s after a start without one. That needs number 2 of the
[backlog](backlog.md): without it, hotcraft first compiles all 94 files that the
test needs, most of them Catch2's.

**The test has to behave as in the real program.** So hotcraft keeps the order
of the files, and links a file that nobody calls if it

- replaces a weak function, or `malloc`, `new` and the like,
- does something at startup or at the end that others could notice: it calls
  code outside the file, or shares a variable with the test's files,
- adds to a section that the test's files read as a list,
- was never compiled, or changed since. Nobody knows what it does at startup.

It leaves out other tests: files that at startup only register tests with
googletest, Catch2, doctest or Boost.Test, and files in the test's own folder
that at startup only call what the test itself calls then. `-v` names them.

When it can still differ from the real program:

- What a file does at startup is known from its last build. If a changed header
  changes that, hotcraft only notices once the file is compiled again.
- Other programs that the test starts, and files that the build makes after
  linking, aren't brought up to date.
- The test runs from hotcraft's own cache folder, so files that it looks for
  next to itself aren't there.
- A function that is only looked up by its name, with `dlsym`, is missing if
  its file is.
- If two files disagree about an inline function, which is a mistake in C++, the
  real program may use the copy of a file that is left out.

Other limits: only Ninja (tried with CMake and Meson), and Makefiles from CMake.
`-flto` is refused. With Makefiles, a build that is already running is waited
for to its end; with Ninja, only until it has made the files that the test
needs. After a crash, the next save builds and starts the test again, as with
`-build`.

## Optimised builds, and builds without `-g`

The same nine edits to a small test program, built with each level, on Linux
x86-64:

| Built with | gcc 13 | clang 18 |
|---|---|---|
| `-O0` | 9 work | 9 work |
| `-Og` | 9 work | 5 work, 4 are refused |
| `-O1` | 6 work, 3 are refused | 5 work, 4 are refused |
| `-O2` | 5 work, 4 are refused | 5 work, 4 are refused |
| `-O3` | 5 work, 4 are refused | 5 work, 4 are refused |
| `-Os` | 6 work, 3 are refused | 5 work, 4 are refused |

All but one of the refused edits got into `main()`, which never returns in this
program. A program whose loop calls a function of another file does better: 19
edits that go against what the compilers worked out about a function
([contracts_test.go](../e2e/contracts_test.go)) are 15 to 19 that work, and the
rest are refused. Neither has run on macOS yet.

Before, hotcraft said "patched" for three to five of the nine, and the program
kept using the old code: the compiler had copied the function into its callers,
or worked out its result.

**How it works.** hotcraft compiles the old and the new source with the program's
own options and replaces every function whose code differs, all at once. Then the
program has the code that a new build would have. This needs four checks:

- The compile of the old source must give the code that the program has.
  Otherwise the options are different, and every save of that file is refused.
- Old code that still runs may rely on the functions it calls: that they leave a
  register alone, never return, or give 0 to 3. hotcraft stops the threads,
  follows their stacks with the unwind tables, and waits up to a second until
  none is in such code. This needs `ptrace` on Linux.
- If a function only computes a result, a compiler calls it once before a loop
  and keeps that result. A caller that is in such a loop would never see the new
  code, so the same wait applies to it.
- A variable that the compiler left out, split or made a constant has no value to
  keep. An edit that needs one is refused.

These are refused too: functions too small for a jump, a pointer to a function
that is now called in another way, one of two functions that share their code
(`-Wl,--icf=all`, `-fipa-icf`), a header whose code is also in a file that isn't
in `compile_commands.json`, and `-flto`. If the program switches stacks itself
(`swapcontext`, Boost.Context), so is every edit that needs the look at the
stacks.

**Turning it off for one file.** `hcc deoptimize FILE` compiles the file with
`-O0` and replaces its functions in the running program. Saves of it stay
unoptimised until `hcc optimize FILE`, which puts the original bytes back, or
optimised code of what was edited meanwhile. What stays optimised: the copies of
its functions inside of other files, a function that is running until it is
called again, and functions too small for a jump. A restart ends it. If lambdas
were added, removed or moved meanwhile, `hcc optimize` is refused. Two kinds
of files are refused: those with coroutines, and with clang those with a static
number that only ever has two values, because clang keeps it as a single byte. A
`bool` is fine.

A program built without `-g` is a problem on macOS even at `-O0`: only the debug
information says which file a static variable or function belongs to. CMake
leaves `-g` out when no build type is set. hotcraft warns about this too, and
refuses the saves that need such a variable or function. The others are patched.
On Linux the symbol table has the file names, so `-g` isn't needed.

## Without `compile_commands.json`

Without `-p`, and without that file next to the program, hotcraft records how
the build compiles each file:

- **Linux:** a small library is loaded into every process of the build
  (`LD_PRELOAD`) and writes down its folder and command. A list of system calls
  to intercept isn't needed: the compiler itself reports how it was started. So
  it doesn't matter who starts it, or whether that is by name or by path.
- **macOS** doesn't let `make`, `sh` and its own compilers load a library. There,
  a folder with links to `hcc` stands in front of `PATH`, one for each compiler,
  `ar`, `ld`, `cp` and `mv`. Each writes down its command and becomes the real
  one. This hasn't run on a Mac yet. On Linux it passes the same tests as the
  library.

hotcraft reads the compiles, the archives and the links out of that. The files
of the program are those that its link leads to, so the checks of a `configure`
script and other programs of the same build are left out. If a file is compiled
twice, the command whose object file went into the program counts. The shared
libraries that the build links are read in the same way.

**A build that has nothing to do shows nothing.** The commands are kept in the
user's cache folder, for the folder in which `hcc` was started, and only the
user can read them. Each has the size and time of the object file it made. If
that isn't the same any more, another build made it, maybe with other options:
hotcraft then runs the command again, and believes it only if the result is the
same object file.

**Files that hotcraft has no command for are named.** The program's debug
information says what it was compiled from. hotcraft watches those files too. A
save of one, or of a header, which they may use, restarts the program; the
build has to compile the file then, so the next save is patched.

**A Makefile that doesn't know who uses a header** links the program again with
old object files. hotcraft compares each object file with the files it was made
from, deletes the old ones and builds once more. If that doesn't help, it says
so and the program goes on.

**Redis**, on Linux with `-build "make -j2 noopt"`: hotcraft recorded all 250
files of `redis-server`, with jemalloc, Lua and the other libraries in the
repository. An edit in `db.c` and one in `server.c` went live, with the same
process and its data. The same worked in a second run, in which `make` had only
those two files to compile.

## Linux arm64

There was no ARM machine to test on. These ran in emulation:

- **User mode QEMU**, gcc 13, signals instead of `ptrace`, no prefix headers:
  13 of the end-to-end tests pass, among them edits, exceptions, state,
  headers, virtual functions, lambdas, statics, atomics and startup.
  `TestOptimisedBuild` and `TestRestart` failed, probably because the test read
  hcc's lines too early; it waits longer now, but they haven't run again. QEMU
  has a thread of its own in the program that blocks all signals, so the agent
  was changed to ignore it. No test has run with clang.
- **Ubuntu 26.04 with its own kernel**, gcc 15, `ptrace`: only unit tests pass.
  `TestWaiting` patched the program three times, then a thread didn't stop in
  time. That was before the fixes below, and it hasn't run again. `TestBody`
  and `TestExceptions` didn't get past the first build in 10 minutes.

The kernel run showed what the other can't. Kernels from 2026 no longer tell a
debugger the first argument of a call it interrupted, and letting go of a
thread that makes a call ends that call. The unit test for this, `TestWaits`,
passed four times out of five; once, one of 200 calls returned early.
`TestStacks` ran out of its 60 seconds in the last run.

`tools/linux-arm64.sh` makes the Ubuntu machine and runs all tests there. It
needs a computer with little else to do: with four busy cores, one C++ file
took over two minutes. The whole suite hasn't been run.

Emulation can't show mistakes in cache flushing or memory order. Those need a
real machine, and so do pages of 16 and 64 KiB.

## What ran?

`hcc ran` counts the calls of the program's own functions for a while, and those
of your shared libraries. Other libraries and their headers don't count. A library
of yours that is loaded meanwhile is named instead.

- **How it counts:** the first bytes of each function become a jump to a small
  piece of code near the program. That adds 1 to a counter, does what those bytes
  did, and goes on in the function. The program's threads are stopped to write
  the jumps, as for a patch, but only for 256 functions at a time.
- **Why not breakpoints:** a function with one ends the program if its thread
  blocks the breakpoint's signal, and signal handlers often block all of them.
  This way needs no signal, and if hcc is killed meanwhile, the program just goes
  on. It keeps the jumps then, so `hcc attach` refuses it.
- **With a debugger:** `hcc ran` doesn't start while one is attached. One that comes
  later does no harm, but breakpoints at the very start of a function may not stop
  the program until the count is over.
- **Quiet first:** functions that run in the first second, while you do nothing,
  aren't watched any longer. They run at full speed again.
- **Debug builds:** all 6,053 functions of Redis and all 1,685 of Doom could be
  watched, and none of btop's 12,604 starts with something that can't be moved. A
  function that can't be watched is named, so that it doesn't look as if it hadn't
  run.
- **A save ends it early,** and hcc says so. What ran before the save is listed.
- **For editors:** `{"cmd":"ran-start"}` answers with an `id` when the quiet second
  is over, and `{"cmd":"ran-stop","id":N}` with the list. Those that watch get it as
  the event `ran`.

In Doom, a shot ran 59 functions, from `I_HandleKeyboardEvent` to `P_LineAttack`
and `S_StartSound`. In Redis, `SET a b` ran 313, from reading the socket to
`setCommand`. Changing 256 functions stopped Redis for 6 to 16 ms on average and
60 ms at most, on a test machine that had far too much to do.

This also brought up a crash in patching: gcc without `-fcf-protection` can start a
loop 4 bytes into a function. A call that was still in that loop went back into the
middle of the 5-byte jump to the new code. Such a function isn't patched any more.

## Debuggers

gdb and lldb attach to a program that hotcraft runs, before or after a patch.
Breakpoints by line and by function, stepping, parameters, locals, statics,
globals and backtraces work in patched code.

- **How they know the new code:** through the interface that debuggers have for
  programs which make code while they run. For each source file of a patch, hcc
  makes a small object file from the one it compiled: its debug information with
  the real addresses, only the loaded functions, and variables where the program
  has them. The agent keeps it in the program and tells the debugger. The program
  goes on meanwhile. It took 20 to 60 ms of CPU time for btop's largest
  files, after the patch, and the object files had 2 to 3.6 MB. Those of code that
  can't run any more are deleted.
- **Breakpoints and patches don't damage each other:** a debugger writes a
  breakpoint over one byte of code, mostly 4 bytes behind the start of a function
  or a little later. On x86-64, a jump to the new code at the very start would
  have that byte in its middle, and the program would jump anywhere. So the jump
  starts at the second instruction, and both values of that byte lead to a place
  that jumps to the new code. Functions that begin in another way get a jump whose
  other 4 bytes are what a breakpoint is, so one more changes nothing.
  Breakpoints can be set, hit and deleted before, between and after patches in any
  order.
- **Otherwise it refuses:** if there is a breakpoint where the jump must go, such
  as at the first byte of an optimised function, hotcraft says so and changes
  nothing.
- **A stopped program isn't killed:** saves wait until it goes on, and so does a
  restart with `-build`.
- **Pausing threads:** a program can have only one tracer. While a debugger is
  attached, hotcraft pauses threads with `SIGPROF`, which gdb and lldb pass on
  without stopping, or with another such signal if the program uses that one.

What doesn't work:

- **`step` from a caller into a patched function.** The debugger waits for it at a
  line of the old code, which doesn't run any more, so the program just goes on.
  Set a breakpoint in the function instead. In gdb it works if gcc built the
  program: after `step` at the call, two more lead to the first line.
- **gdb stops twice** at `break FUNCTION` if gcc built the program: first in front
  of the jump, where the parameters have no values yet, then in the new code.
- **Thread-local variables** in patched code show their values in gdb, but not
  those declared inside a function, and none in lldb.
- **lldb can leave a program stopped** when it detaches, also one that runs without
  hotcraft. `kill -CONT PID` lets it go on.
- **Functions that weren't patched** keep the line numbers of the last build, so
  they are off if lines were added above them.
- **Optimised files on Linux, while a debugger is attached:** only one tracer can
  look at the program's stacks, so hotcraft can't tell what is running. Saves
  that need to know are refused until the debugger is detached. After
  `hcc deoptimize`, once no optimised code of the file runs any more, its saves
  work with a debugger. `hcc optimize` also wants it detached if a function
  doesn't begin with a frame pointer: a breakpoint there can't be told from the
  jump.
- **Optimised functions of a `-no-pie` program:** a breakpoint set within the first
  5 bytes of one after it was patched can crash the program.
- **lldb 18 itself has two mistakes** that programs without hotcraft have too, if
  you interrupt them while they run into breakpoints that lldb skips. After
  `detach` the program can stay stopped, and `kill -CONT PID` wakes it up. And if
  you delete a breakpoint while the program runs, it can stay in the code, and the
  program dies from it after `detach`. In a small program without hotcraft, 12 of
  96 detaches left it stopped and 2 killed it. Deleting 1084 breakpoints while it
  ran left 15 in the code. So wait until lldb says "stopped" before you delete one.

## Shared libraries

A source file can be in the program, in libraries, or in several of them. A
save reaches every copy, or none. The [test program](../e2e/testdata/libs) is
linked with one library, loads another with `dlopen`, and has one source file
in all three.

- **Which copy a call reaches** is the loader's choice: the program's `foo`
  comes before a library's. hotcraft reads that choice from the library's own
  tables instead of working it out again.
- **A library that is loaded later** has the code of its last build. hotcraft
  knows the saves since then. The thread that called `dlopen` waits until they
  are in, 5 seconds at most, and nothing waits before the first save.
- **After `dlclose`** the library's variables and patches are gone, as without
  hotcraft. A patch is dropped and made again if a library was closed while it
  was prepared, so no jump is written into memory that something else uses now.
- **Two modules with a function of the same name:** the loader takes one of them.
  hotcraft says why it doesn't patch when an edit changes only the other one, or
  when a function is new or gone and the loader would now take another.
- **Thread-local variables** of a library loaded later have no fixed place. On
  x86-64, patched code asks `__tls_get_addr` for all of them, which is a little
  slower than what the compiler makes for a program. On Linux arm64, a function
  that uses one isn't patched, only those of libraries that the program starts with.
- **New source files** only join the program itself. An edit of a library that
  needs one is refused, and a file that the build puts into a library is never
  added to the program instead.
- **A source compiled in several ways,** with other options for each library,
  is matched to its library by comparing the project's object files with it.
- **The program itself can be somebody else's,** also stripped, if the
  libraries are yours: an editor plug-in, for example.
- **After `hcc attach`,** calls of `dlopen` and `dlclose` don't pass through
  hotcraft. It looks for new libraries ten times a second instead, so one that is
  loaded later runs its old code for a moment. And your libraries stay in memory:
  after `dlclose`, the next `dlopen` returns the same library, with its variables
  and patches. One that hcc edited before, or that was built again since it was
  loaded, isn't patched.

## New globals and thread-locals

A new global is set up before the first function that uses it goes live, and
destroyed at exit like the others. Only its own startup code runs, once.

- clang makes a function for each global. gcc makes one for the whole file, so
  hotcraft compiles the file again with an `init_priority` for the new globals,
  and checks that what is left is exactly what ran at the start. That doubles
  the time of such a save, and needs gcc 13 or newer. References, `auto` with a
  lambda and several variables in one declaration are refused, and so is a new
  `const` number that another new global uses: gcc would take it for 0 there.
- The startup code runs while the program goes on: in `hotcraft_frame()`, or on a
  thread of its own if the program doesn't call that. So hotcraft follows
  everything it can call, and refuses the change if that gets to a variable of
  the program: another thread could be using it. New globals that need each
  other are fine.
- If it crashes or throws, the program ends, as it would at the start. If it
  takes more than 10 seconds, nothing is patched; the next save looks again.
- A changed initial value still needs a restart, and so does a change to a lambda
  or a static function that only computes one: it has run already. So does
  removing a global with gcc, unless that undoes a change.
- A function with the attribute `constructor` or `destructor` can't be added: it
  would never run. A removed `destructor` function is refused too, as it still
  runs at exit.

The loader can't add thread-locals to threads that run. Each thread gets a block
of memory for the new ones when it first uses one. On x86-64, patched code calls
the agent for them instead of `__tls_get_addr`. On macOS, the variable's
descriptor names the agent's function instead of dyld's. There is room for
256 KiB. New thread-locals are still refused on Linux arm64, in libraries, and on
Linux in optimised files and with a `tls_model` of their own.

A file has one function that sets up all its thread-locals with a constructor,
and each thread runs it once. So the first such variable of a file can be added,
and a second one can't. Those inside functions and inline ones have no limit.

Patched code can use the thread-locals of your libraries. Those of other
libraries only work if the program used them before, as hotcraft doesn't know
where threads have them. On Linux, libstdc++ has one for `std::call_once`, which
`std::async` and `std::promise` use too.

- **In a library,** a new global is destroyed by `dlclose`, like the others. A
  library that the program loads later has the code of its last build: if a new
  global was added since, its edits are refused until the next save of the file.
- **In an optimised file,** a new global with gcc must be the first one that
  needs code to set it up, because that code can't be compiled apart. clang has
  one function for all of them too then.
- **`hcc optimize`** is refused after a new global was set up while its file ran
  without optimisation.

## Known limits

- **Recording a build** misses compilers that are linked statically (Linux) and
  builds that throw away the environment. On macOS it also misses a compiler that
  is called by its path, as CMake does, and one from a folder that the build
  itself adds to `PATH`. CMake makes a `compile_commands.json` with
  `-DCMAKE_EXPORT_COMPILE_COMMANDS=ON`. A folder that `cmake` or `configure` sets
  up during `-build` on macOS remembers hotcraft's link as its compiler; it goes
  on working as long as `hcc` and the cache folder are there.
- **"What ran?" lists calls.** A function that was already running, such as `main`,
  isn't in it. In an optimised build, neither are functions that the compiler copied
  into their callers. In patched code, a function that calls itself may count only
  once. On arm64 the count can be a little too low when several threads call a
  function at the same moment.
- **Linux: a patch restarts some timeouts.** `epoll_wait`, `semtimedop`,
  `sigtimedwait` and sockets with a timeout wait their full time again after a
  patch. `poll`, `select` and `nanosleep` keep the time that was left.
- **Linux without `ptrace`:** if a debugger is attached, or a container forbids
  `ptrace`, hotcraft pauses threads with a signal and says so. Waiting
  calls then return early, a thread that blocks all signals makes the patch
  fail, many saves of optimised files are refused, and changed structs need a
  restart in spite of [hooks](hooks.md). hotcraft then can't say either which
  functions still run their old code.
- **`hcc attach` refuses** programs that are statically linked, stopped or held
  by a debugger, that restrict their own system calls (seccomp), that run with a
  shadow stack (CET), that use musl or ThreadSanitizer, that were patched
  before, or whose file was built again since they started. No machine with a
  shadow stack was there to try: that check is only tested on the text the
  kernel writes. It needs Linux 5.6 and glibc 2.34. With an older glibc, a
  program linked with `-pthread -ldl` should do too, but that hasn't been tried.
  Linux arm64 is refused.
- **Attaching leaves a little behind:** one open file and one copy of the agent
  stay in the program each time, and `dlclose` doesn't unload your libraries any
  more.
- **If hotcraft is killed while it attaches,** calls such as `epoll_wait` in other
  threads can return early.
- **Lambdas:** adding, removing, moving and changing them goes live. A closure
  that exists runs its lambda's new code, or keeps the old code if the lambda
  was removed. Refused are other captures or parameters, and several changes in
  one function that leave it unclear which lambda is which, such as two constants
  that change places. Two saves often work then. A lambda replaced by another with
  the same captures and parameters, in the same place, counts as changed. In an
  optimised file, only the code of a lambda can change: adding, removing or moving
  one is refused, because such a file doesn't have the code of each.
- **A changed coroutine is refused:** one that waits would go on in the new code
  with the variables of the old.
- **A function that never returns keeps its old code,** such as a main loop.
  Moving the loop's body into a function of its own makes it editable. In an
  optimised build, that code can hold a copy of the function you edit. hotcraft
  then names the loop as what still runs its old code.
- **The code that a library runs while it is loaded,** the constructors of its
  globals, is that of its last build. Later saves of it go live afterwards.
- A library that was changed after its build, replaced on disk after it was
  loaded, or stripped isn't patched. hotcraft says why.
- Libraries loaded with `dlmopen` aren't seen, nor is anything in system folders.
- A library that is loaded while one of its files runs without optimisation, after
  `hcc deoptimize`, keeps its own code of that file, and later edits of the file
  are refused as long as it is loaded. hotcraft says so.
- **Optimised builds:** hotcraft can't see copies of a function in a file that
  isn't in `compile_commands.json` and has no debug information. If the program
  switches stacks itself, many saves are refused; a library that does so without
  the program's own files calling it isn't noticed. If a header declares a
  function with `__attribute__((const))` or `pure`, a running loop in another
  file may keep its old result, and so may one in the same file if the function
  calls such a one of a library whose sources hotcraft doesn't know. Builds with
  `-flto` are refused.
- **Linux without `-g`:** two source files with the same name can't be told
  apart, so an edit to one of them is refused.
- **What needs a restart although only functions changed:**
  - a class gets its first destructor or copy constructor, or loses the last:
    functions pass and destroy its objects in another way then;
  - the names of an enum get other values, and something in memory is of it.
    Values can be added at the end, also in front of a last one that counts
    them;
  - a function that ran at startup (`constructor`), or that picks another one
    then (`ifunc`, `target_clones`), and functions that call those;
  - one of several functions in a section with a name, and a new, larger or
    moved variable in such a section;
  - the first use of a library's variable, such as `stderr`, in code that gcc
    optimised;
  - an alias that names another function, and calls that `--wrap` redirects;
  - a new function that a library has too, or that was only declared `weak`,
    if older code calls it;
  - one more or one fewer of several static variables with the same name in
    one function;
  - a function that puts addresses of its labels (`&&label`) into memory
    itself. A static table of them is fine;
  - a source in assembly or Objective-C.
- A file that `.incbin` reads is only watched if its name is in the source file
  as a string.
- A restart loses the program's state, and processes that it started are left
  alone: one that holds a port may keep the new program from using it.
- Only sources, headers and `compile_commands.json` are watched. After a change
  to `CMakeLists.txt`, save a source too.
- New files are only found next to the known ones, and in new folders there. For
  others, `compile_commands.json` has to list them.
- Patched memory is never freed (16 MiB for code).
- Intel Macs aren't supported yet. Linux arm64 has only run in emulation.
- **Linux arm64:** a call such as `epoll_wait` may rarely return `EINTR` after
  a patch, probably if it had only just begun. In theory it could also be
  repeated with the first argument of an earlier call. The compiler must know
  `-mno-outline-atomics`. With 64 KiB pages there is room for 256 patches, as
  each takes a page.

## Next

1. Run `hcc attach PID` on a Mac.
2. The game on Linux: no program with a window has run there yet.

## Running the tests

```bash
go test ./e2e
```
