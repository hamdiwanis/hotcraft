<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# Spike results (2026-12-23)

**Verdict: go for `hcc run`.** An unmodified C or C++ debug build can be
patched while it runs, on macOS arm64 and Linux x86-64, with its state kept.
So can a program that is already running, with `hcc attach`.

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
| 9 | Attach to a running program | ✅ on one machine | ✅ on one machine, with gcc 13 and clang 18 |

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
| Waiting calls that return early | none, with [a rare exception](#known-limits) | after every patch |
| A thread that blocks all signals, or waits for them all | patched | patched, unless it does so without the C library |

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
   signed with the hardened runtime. Everything that a start script runs loads
   the agent too, so each process first says which file it runs, and only the
   program gets an answer. A static program is refused before it starts:
   earlier, the first dynamic program that it ran was taken for it.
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
- **Linux without `ptrace`, a thread that waits for all signals** (`sigwait` after
  `sigfillset`): it got the signal that hotcraft stops threads with, and programs
  took it for a request to end. hotcraft now uses signal 33. glibc keeps it for
  `setuid` and leaves it out of every set, so no thread blocks it or waits for it.
  `sigwaitinfo` without a time limit goes on waiting after a patch, if it was
  already waiting when hotcraft looked.
- **Linux without `ptrace`:** programs that were started during a patch got files of
  the agent.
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

Starting took 5 to 7 s on the Mac and 52 s on the CI machine, because hotcraft
compiled every file once before it began to watch. That is over: see
[Fast start](#fast-start).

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
  it kept running its old code. hotcraft now moves the loop, restarts the program
  if it can, or says so. See
  [Functions that never return](#functions-that-never-return).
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
- **It is checked before it's used.** The file is compiled both ways. Both have to
  read the same headers and give the same functions, variables, startup code and
  type layouts. With gcc every byte counts. clang orders functions differently
  this way, and may lay out a function's stack differently or keep an exception
  handler that can't run. Such functions count as equal if they call and use the
  same things and the preprocessed text of the file is the same both ways.
- It isn't used where the compiler could take something else than in the build: a
  header of another folder would find a file next to the source, a pragma such as
  `pack` goes on after the headers, or the text has `__BASE_FILE__`,
  `__TIMESTAMP__` or `__has_embed`. `-v` says so.
- Before each use, none of the headers may have changed, the system's included.
- If the fast compile fails, the normal one runs too and has the last word. So
  a mistake is reported a little later than before, but it's always a real one.
- When a header or the list of includes changes, that save takes the normal
  compile, and the header is precompiled again. Editing a header is therefore
  not faster.
- The precompiled headers take about 30 MB per file in btop, in the temporary
  folder, and at most 1 GB. They are deleted at the end, or by the next run if
  hotcraft was killed.

## Parts of unity files

For the compiler a unity file is one source, so a save of any file in it took as long
as all of them. What could be won, in CPU seconds for one unity file with 8 sources, a
debug build on a busy x86-64 machine, best of 3 or 4:

| | the whole file | its headers precompiled | one source's part |
|---|---|---|---|
| yaml-cpp, gcc 13 | 1.58 | 1.22 | 0.35 to 0.91 |
| yaml-cpp, clang 18 | 1.37 | 0.91 | 0.23 to 0.63 |
| leveldb, gcc 13 | 1.20 | 0.87 | 0.26 to 0.70 |
| leveldb, clang 18 | 0.85 | 0.57 | 0.12 to 0.40 |

In box2d, which is written like C and includes little, the whole file takes 0.2 s. There
is nothing to win.

A complete save with `hcc`, for an edit in yaml-cpp's `emitter.cpp` after the first one,
best of 10 to 15 with a load of 27 to 57 on 4 cores:

| | Before | Now |
|---|---|---|
| gcc 13 | 2.4 s | 1.1 s |
| clang 18 | 1.9 s | 0.8 s |

0.1 to 0.2 s of each is the link. To prepare a part took 5 to 14 s in the background there.
The first save of a source, and one that comes before its part is ready, take as long as
before.

How it works:

- **A part** is the unity file without the bodies of the other sources' functions. Each
  of those calls a function that doesn't exist instead. Everything else stays: types,
  macros, templates, variables, and the names that one source has from another. What
  comes before the source is precompiled.
- hotcraft prepares it in the background: at the start for the source that changed
  last, for others after their first save. It keeps up to 4 parts of a unity file.
- **The part is compiled twice,** before the edit and after it. Only the functions that differ
  between these two go into a copy of the last compile of the whole file, with the data that
  they use. From there on, a save is checked and linked like any other. So
  hotcraft never compares a part with the whole.
- **The edit has to be inside the body of a plain function.** A body may matter elsewhere
  if the function is a template, `inline`, `constexpr`, in a class, or has no written result
  type (`auto`). If it has a new macro, a pragma or `__COUNTER__`, it isn't plain either.
- **Compilers do look at other functions,** even without optimisation. gcc and clang leave
  out the clean-up for exceptions in a caller if they see that nothing is thrown. gcc doesn't
  align the stack for a function that doesn't need it. If an edit changes that,
  and a caller's body isn't in the part, the whole file is compiled.
- In all other cases too: a header or a second source changed that has no part, the part
  doesn't compile, a type has another layout in it, or a source uses `__COUNTER__` or
  `__INCLUDE_LEVEL__`. Optimised unity files, and those with sanitizers or modules, are
  never split. `-v` says why.

To check it, a test that isn't in the repository edited up to 3 functions in each source of
yaml-cpp and leveldb, with gcc 13 and clang 18. The edits added static variables,
lambdas, texts and classes with virtual functions. 281 of them only needed a part, and the
result of each had the same functions, variables, types and lines as a compile of the whole
file. 34 took the whole file. Nearly all of these edits were in an empty body, which
hotcraft took for a change outside of it, or the test had put them into an initialiser
such as `m_stream{}`. The first is fixed since, but the two projects weren't tried again
after that. No part of `exceptions.cpp` could be prepared: it only has empty destructors.
`TestUnityDecision` makes the same comparison for small files.

This ran on Linux x86-64 only, not on arm64 and not on a Mac.

Two things remain. A part can only be more careful than the whole: a function in it may
align the stack or clean up where that isn't needed. When the whole file is compiled
later, such a function can be patched once more without an edit. And clang before 17 numbers the
lambdas of a whole file in one row, so a new lambda can get another number in a part. If
the whole file has that number for another one, it is compiled.

## Fast start

hotcraft starts to watch before it has compiled anything. It still compiles every
file once, to compare saves with, but in the background while the program runs.

btop 1.4.5, built with gcc 13 on Linux x86-64, once with each version. The machine
was badly overloaded (a load of 80 to 100 on 4 cores), so only the ratios say
something:

| | Before | Now |
|---|---|---|
| Watching after | 430 s | 3.9 s |
| A save right then | 60 s | 474 s |
| The next save | 43 s | 45 s |

So at first the wait only moved to a save right after the start. Now a save that
only changes function bodies doesn't wait for the other files. The same btop
again, with a load of about 20:

| | All files first | Only its own file |
|---|---|---|
| A save right at the start | 80.5 s | 20.9 s |
| The next save | 11.2 s | 12.5 s |

The first save still takes longer than the next one: its file is compiled twice,
as it was and as it is now, next to the background compiles of the other files.
These are single runs on a shared machine. "Right at the start" means
as soon as hotcraft said that it watches.

SQLite, with the edits of the [real programs](real-programs.md): the first one was
live after 2.3 s, while hotcraft needed 30 s for all files.

A test program with 200 small C files was watched after
0.3 s on the same machine.

How it works:

- **At the start** hotcraft reads which functions the program and your object files
  have, and which headers the sources include. It looks for `#include` lines
  itself, which takes far less time than a preprocessor, and takes every one for
  true. It keeps the text of all these files in memory.
- **In the background** it compiles them at a low priority, the one that changed
  last first. If a save has to wait for one that hardly gets any processor time,
  because something else is being built, that compile begins anew at the normal
  priority.
- **A save that only changes what functions do** needs only its own file, which is
  compiled before all others, as it was and as it is now. It goes in at once if
  each of these functions is in the program once.
- **Any other early save** waits for the files that are left, and hotcraft says how
  many. They then compile at the normal priority. `hcc ran`, `hcc deoptimize`
  and a restart with the changes wait too.
- **Afterwards** hotcraft links the early patches once more, with all it knows by
  then, and compares. If something differs, it says that the first patch was
  wrong and why, and that the program has to start again. With `-build`, hotcraft
  does that.
- **A file that was saved before hotcraft had compiled it** is compiled as it was
  at the start: in a copy of the project's folders, with links to the files that
  haven't changed. Files have their old times there, and headers that are new are
  left out. If only a macro names such a new header, hotcraft refuses to patch the
  source.
- After a restart with `-build`, only what changed is compiled again.

- **For the next start** hotcraft keeps the object files of this first round, and then only
  compiles what changed since. One is used again if the source, all its headers, also the
  system's, the command, the compiler and the variables that matter to it are as they were,
  by what is in them and not by their dates. A new header that the compiler would find first
  counts too. Files with modules or with a profile always compile. On a busy machine, hotcraft
  knew all of Redis (122 files) after 58 s and 134 compiles the first time, and after 10 s
  and 1 compile the second time. The object files took 8 MB.

These early saves wait, because the other files can matter:

- A change of a header, or of several files, or another `#include`.
- A new, removed or changed function, variable, constant, type or lambda: another
  file may use it, or have one of that name.
- An inline function, a template or a weak function: other files have copies.
- A source that another one includes.
- A function that a thread stays in, such as a main loop. Any function, if hotcraft
  can't look at the threads: it has to use signals, and a thread blocks them.
- Anything in a program with optimised files, with libraries of its own, with
  [hooks](hooks.md), with a debugger attached, that has forked, or that
  [shares hcc](processes.md) with another one.

hotcraft doesn't compare saves with your own object files, although an earlier
version did. They have several functions in one section, without a trace of the
references between them, and the first save of a file took two compiles. Lambdas,
constants, moved functions and restarts without a build need more than that.

It does compare their age. If a header is newer than an object file that the
program was linked from, the build has missed a change: hotcraft then refuses to
patch that file, or has `-build` make it again.

A header that only a macro names is known once its file is compiled. If it is
newer than the program, hotcraft says so then, and restarts with `-build`.

What it brought up: changing only what a function catches, such as `catch (A &)`
to `catch (B &)`, ended in "no function changed". The code is the same at `-O0`;
only the exception table differs. That counts now.

**The same text again.** An undo, `git stash` or a switch back to another branch
brings back a text that hcc has compiled before. It keeps the last 20 object
files of each source, at most 200 MB in all, in its temporary folder, and takes
one if everything is as it was then: the compiler, the source and all headers,
also the system's, by what is in them and not by their dates. A new header that
the compiler would find first also counts, and so does one that
`__has_include` asks for. A file that includes a name from a macro always
compiles. What comes back is compared with what the program has now, like any
other save.

On a busy Linux machine, a small file with five of the standard library's
headers took 0.7 s to compile and 12 ms to find again. With a 3.6 MB object
file it was 50 ms.

## Restart with the changes

A change that can't be patched goes in with a restart, without a build. With
`-build` that happens by itself, without it when you press Ctrl-\ or run
`hcc restart`.

Measured with the small test programs, on a busy cloud machine with 4 cores:

| | gcc | clang |
|---|---|---|
| Restart, the changed files already compiled: median (longest) | 59 ms (103 ms) | 50 ms (107 ms) |
| Build command that it replaces: median (longest) | 4.5 s (13.0 s) | 2.7 s (13.7 s) |

After a crash the fix has to be compiled first, as with every save. Larger
programs aren't measured yet.

- hotcraft starts the file of your last build again. The agent makes it wait
  before the program's own code runs, so no object exists yet, and links all
  files that changed into it. The old program runs until that has worked.
- Changed functions get a jump, as in a patch. Variables get their new initial
  value. One that grew or got another type moves, together with everything that
  uses it. Startup code runs in the order a build would give it.
- If hcc dies while the program waits, the program goes on as it was built.
- The program's file on disk stays the old build. hotcraft says so once.
- Later saves are patched as before.
- A program that waits [after a crash](#crash-fix-continue) can start again too.
  The new one has all that was saved, so if that still crashes, the new one waits.

The tests compare what the restarted program prints with a real build of the same
sources: fields, base classes, virtual functions, startup code and its order,
statics of functions and templates, constants, lambdas, thread-locals, aliases and
alignment, in C++ and C, with gcc and clang.

It still needs a build, or is refused without `-build`, when:

- only the linker can do it: a new library, or a new entry in a list that the
  linker collects from a section of its own.
- a source file is new, renamed or gone since the build, or has other compiler
  options than those that a patch can follow.
- it isn't clear what the linker would do: files have different versions of an
  inline function, or a file gets its first startup code and the order of the
  others isn't known.
- something without source, such as a library or assembly, uses what moved.
- a source in assembly or Objective-C changed, or one that hotcraft has no
  command for.
- the change is in a function that picks another one at startup (`ifunc`,
  `target_clones`), in what that uses, or in a function that calls the result.
  The choice is made before the program can be made to wait.
- one of several functions in a section with a name changed, or a function that
  `--wrap` redirects, or a new function has the name of one in a library.
- a library that the program starts with has another initial value, or runs code
  while it is loaded and has any change: that has happened before hotcraft can
  change it. Other changes of such libraries come along.
- code that runs at the end changed, or there is no room left: near the program
  for code, or in the 2 KB for each thread's new thread-locals. On macOS, new
  thread-locals always need a build.

`HOTCRAFT_RESTART=build` turns this off, and every restart builds.

## Restart with a build

With `-build CMD`, hotcraft builds the program when nothing else is possible, so
every save that builds ends up running. Tried on btop on an Apple silicon Mac,
with `ninja -C build`, before restarts could do without:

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
  The same goes when hcc itself gets SIGTERM, or SIGHUP because its terminal or
  editor is gone. A second signal doesn't wait.
- If a file is saved during the build, hotcraft tries once more to patch the program
  that runs, because the two saves may only work together: a call, and then the
  function. If that is refused too, it builds again. With several programs under one
  hcc, it builds again at once.
- That goes for files too that only the new build has. hcc looks when each of them was
  saved. A header that only the compiler names is found after the restart, when hcc has
  compiled everything once. If the program has an older version, hcc builds and restarts
  again. The same if `compile_commands.json` gets a file that the program already has.
- A header that is deleted during the build counts as saved, and so does another command
  in `compile_commands.json`, or in a file that it reads options from, for a source
  that was compiled before. A new name or
  other rights don't count.
- A source that is compiled after its command changed may still have the old one: the
  build tool can have read the list before. After the restart, hcc compiles such a file
  and compares the object files. If they differ, it builds again, once.
- A restart needs the build if a listed source is new and may belong to a library, if a
  source isn't listed anymore, or if nobody knows what a library was built from.
- The first build is judged in the same way. Until the program has started again, hcc
  keeps in mind when the first of the builds began: one that failed, or that a restart
  cut short, may have left object files with an old text.
- Before each build, hcc has the object files made again that were made with other headers
  than the compiler finds now. make doesn't notice that a header is gone, or hides another.
- For a second build, hcc does the same with the precompiled header, if the list says how
  it is made. If hcc doesn't know what an object file is called, or a precompiled header, it
  compares the program with the sources after that build.
- After a crash (SIGSEGV, SIGABRT and the like) that the program can't go on
  from, hotcraft waits for the next save, then starts the program again. If the
  program ends in any other way, so does hotcraft.

The restart tests also pass on real Linux x86-64 with gcc 15 and clang 21. There,
stopping the old test program and starting the new one takes about 5 ms; on the
Mac it's 0.2 to 0.3 s. btop hasn't been restarted on Linux.

**On demand.** `hcc restart` and Ctrl-\ restart without a save, with all changes
so far, also those that were refused.

`hcc status` and `hcc restart` reach the running hcc through a Unix socket in a
folder that only the user can enter. A request waits while a save compiles, but
not during a build. Editors use `hcc watch`, which prints an event for everything
that happens: [protocol.md](protocol.md).

**A build can miss a save.** If a file is saved while the build compiles it, its
object file is newer than the save but has the old code, and `make` leaves it at
that. The `make` that comes with macOS also misses a save in the same second as
the last build. hotcraft would then have run old code and taken it for new. Now
it gives the object files of such sources the date of 1 January 1970 and builds again.
Deleting them isn't enough: with `.SECONDARY` in a makefile, as PostgreSQL has it,
`make` doesn't miss an object file that is gone. If a build doesn't look at dates and
leaves them as they are, hcc deletes them and builds once more.

This also fixed a mistake in plain patching: when two files were saved together
and one didn't compile, the other's change was lost until it was saved again.

## Functions that never return

A call that began before a save goes on with the old code. Most calls end soon,
and the next one gets the new code. A main loop doesn't end, so hotcraft moves
the call that runs over to the new code:

```
✓ patched main, and moved its running loop to the new code · 212ms
```

At `-O0`, every variable is in memory between two statements. hotcraft looks
for a statement that every round of the loop passes, and puts a jump there that
leads to the same place of the new version, before any statement that is new
there. Each thread and each recursive call moves when it gets there, and later
edits move it again.

It does so only if it can show that the new code finds everything in the
place it expects. It compares the machine code of the two versions, their line
numbers and their variables:

- Nothing that ran before that statement may have changed, and the loop has to
  come to everything that did. Code that looks the same counts as changed if it
  uses another variable, such as one with the same name in an inner block or a
  parameter of an inlined function.
- If the new version keeps its variables in other places, because one was
  added for example, the file is compiled a second time and hotcraft gives the
  variables the places they have in the running call. This works on x86-64
  only. clang mostly needs no second compile: it puts new variables after the
  others.
- gcc 13 and 15 lay out the stack frame in another way if they may use AVX
  (`-march=x86-64-v3`, which is what Ubuntu's amd64v3 packages do by default) or
  AVX-512. hotcraft knows these frames, and those of a version with AVX next to one
  without.

This is what can't move:

- edits before the loop, or of a constant whose address was taken there, a changed
  type, other values for the names of an enum that a variable has, and variables
  declared in another order
- functions of optimised files, and those that have an attribute for optimisation
- a function that gets its first array, if clang checks the stack
  (`-fstack-protector`), and lambdas that capture something else
- functions with `setjmp`, `vfork`, a computed `goto`, `alloca` or arrays of
  variable length, and those built with the address or thread sanitizer
- functions with a variable that has to be aligned to 32 bytes or more, such as an
  `__m256`
- functions with AVX-512 instructions that do more with a variable than copy it
- with gcc and AVX, some functions with so many parameters that a part of them is on
  the stack
- a new variable, if the frame of the call would grow beyond 128 KB, or if
  hotcraft can't tell a temporary C++ object from the end of the variable
  before it
- a new variable, if the thread's stack is small. A moved call can need more stack
  than a new one, and that may be at most a sixteenth of what is left. In a stack
  that the program made by itself, such as a coroutine's, hotcraft can't see how much
  is left, and doesn't move such a call
- with clang, a new call of an `always_inline` function, or one less, if something in
  the function is called with so many arguments that clang saves registers for it
- with gcc, a new variable in a function whose assembly code changes registers that
  belong to the caller (`rbx`, `r12` to `r15`)
- if threads can only be paused with signals, loops where no such statement
  begins with an instruction as long as the jump (5 bytes on x86-64)

`TestRandomLoops` writes programs with random loops, edits them at random
places while they run, and compares every line they print with what the
edited program should print. Some have threads that miss a few saves, small stacks,
inlined functions, several variables with one name, or assembly code.

If a call can't move, hotcraft says why:

- **`main` is certain.** It runs until the program ends, so hotcraft doesn't
  call a change to it "patched". With `-build` it restarts the program at once.
  Without, it says that a restart is needed, and patches the other functions of
  the save.
- **Other functions are watched.** After a second, hotcraft looks at the
  threads' stacks and names the functions that still run their old code. With
  `-build`, it restarts the program if such a call has been at work for 3 more
  seconds.
- **No restart** for a call that only waits, such as for input: it may end with
  it. But if it's the function that a thread was started for, waiting makes no
  difference, because nothing will call it again.
- **No restart** while a thread waits after a crash.
- **No restart** because of a debugger's breakpoint in the place of the jump. The
  function keeps its old code until you delete it and save again. This is known
  only for breakpoints that are there before the save.
- **No restart** if the new code was seen running too, as in a function that
  calls itself, or if you took the change back. And if the old call returns
  before the new program is ready, the old one goes on.
- If the restart fails, the program goes on, and the next save tries again.

If a call can move but waits in a function that it called, hotcraft says that it
goes on in the new code when its loop begins again, and then that it did. This
needs no restart, however long it takes. A call in an inner loop that comes after
the edit moves when it leaves that loop, and is watched like the others.

A slow function that works for more than 4 seconds looks like a loop. If it
can't move, changing it while it runs restarts the program.

On Linux, hotcraft finds the callers with the tables that libraries have for C++
exceptions. The first version followed frame pointers, which many libraries
don't keep. In the game, with SDL and OpenGL below it, 9 of 30 looks found none
of the game's functions. Now 25 of 25 looks agree with gdb. Code that a library
makes while it runs, such as Mesa's shaders, has no tables; then hotcraft
guesses as before, and doesn't restart because of a guess.

A fibre that is switched off isn't on any thread's stack, so hotcraft doesn't
find old code there and gives no hint.

With clang, `main` can change without an edit to it: when a function in the same
file begins to call something that may throw, `main` gets code for that. Its loop
then moves like after an edit, or the program restarts.

## Crash, fix, continue

The crashed thread waits. The next save is patched in, and the function that was
fixed runs again with the arguments it had, in the same process.

**What was tried first,** on Linux x86-64 with gcc 13 and clang 18:

| | A signal handler in the agent | hcc stays attached with `ptrace` |
|---|---|---|
| Each signal that the program gets | 2.9 µs, as without hotcraft | 11.4 µs |
| A debugger can attach | yes | no |
| Works in containers and on macOS | yes | no |

Both can put a thread back to where it was called. So it's the handler: it
unwinds the stack, reports it, and waits. hcc decides, and the thread returns
from the signal with other registers. Unwinding takes 1 to 31 µs, and about 30 ms
for the 74,700 calls of a full 8 MB stack.

These go on after a fix, with both compilers: a null pointer, a division by zero,
`strlen` of a null pointer, `assert`, an exception that nobody catches, a call to
an address without code, endless recursion, and a crash on another thread.

How it works:

- **Which function runs again:** the innermost one that the save changed. If the
  save changed none of them, it's the one that crashed. After an endless
  recursion it's the outermost call, so that the stack is free again.
- **Its arguments** come from where the function saved them at its start.
  hotcraft reads its machine code to find that place, and to be sure that nothing
  has changed them since. If something may have, or if its loop
  [moved to new code](#functions-that-never-return), the function is left
  instead, if it returns nothing.
- **A crash and a save at the same time:** each crash knows how many patches were
  in place. One from before goes on with the save that was just compiled, one of
  the new code waits for the next.
- **Other threads go on** while one waits. The waiting one runs no signal handlers
  of the program. Thousands of threads can wait.
- **Exceptions:** one that nobody caught, or that the abandoned calls had caught, would
  stay the current one. The crashed thread ends those catches before it goes on. How
  many they are, hcc finds out from the exceptions that the C++ library has for the
  thread, and from which functions have a `catch`. If both the abandoned calls and those
  that stay could have caught one, it refuses.
- `hcc skip` leaves the function, which then returns 0. `hcc retry` runs it again
  without a save.
- If hcc ends or is killed, the program dies of its crash, with the exit status
  and core dump that it would have had.

**It isn't safe to go on** if the abandoned calls would leave something behind,
because nothing cleans up after them. hotcraft gives the reason, and the program
ends as it would have without it:

- the heap is damaged, or the crash is in a library function that may hold a lock
- a function has a lock, or an object whose destructor does more than free memory
- a function was just setting up a static variable: the next call would wait for it for
  ever
- a function is from an optimised file
- the crash is in `main`, in startup code or in a [hook](hooks.md)
- the program was just told to end
- the stack is damaged, or a signal handler was running on a very small one

**What to know:**

- What a function did before it crashed happens twice, such as counting something.
- Memory that the abandoned calls had allocated is never freed.
- Files compiled for a newer CPU, such as with `-march=native`, work too. Ubuntu's
  `amd64v3` gcc does that by default. A function that takes a whole 32-byte vector, or
  that uses mask registers or registers above `xmm15` as AVX-512 has them, can't
  run again.
- hotcraft can't recognise every lock. It looks for calls to functions with
  "unlock" in their name.
- A program that handles these signals itself, as many crash reporters do, keeps
  doing so, and hotcraft sees nothing of the crash. With AddressSanitizer you get
  its report, and the program ends. With gcc's `-fsanitize=undefined` the program
  waits as usual.
- Only the main thread survives a full stack: it needs a second stack for the
  handler, and that of other threads is the program's business. After `hcc attach`,
  the main thread doesn't either.

All of this works on macOS too. There, dividing a number by zero isn't a crash: the
processor gives 0.

## New source files

A file that is added while the program runs goes live when something calls it.
From then on it is like the others: its saves are patched, its headers watched,
and its variables keep their values.

- **With `compile_commands.json` up to date:** hotcraft reads the file again when
  it changes, and takes over new files, removed ones and changed options. New
  options that only change what the code says (`-D`, `-I`, warnings) are patched
  like an edit. All others, such as `-O2` or `-std=`, need a restart. That is also
  so if they are in a file that a command names, `@FILE` or `--config=./FILE`. Its
  text is kept: some builds delete it when they are done. A changed file of
  `-specs`, or any of them in a recorded build, needs a new build.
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
- **Variables that move** without a function that uses them keep their values too,
  if one file loses the variable and exactly one gets it in the same save. If
  there are more, hcc refuses. The same goes for a C++ function that gets other
  parameters, or is `const` now: its static variables go to the new one if it's
  the only one with that name.
  This also works over several saves, and for a file that is deleted or no longer in
  `compile_commands.json`: hcc remembers a variable that no file has for a while, as
  long as the program still uses it. The one that is in use goes on, not an older copy.
  In a library that the program is just loading, hcc doesn't need to know which one is
  which, if they still have their initial values and none of the library's files runs
  code while it is loaded.
- **A file that is gone** can leave functions that others still call. They go on
  as they were, until something changes that the file was made from. That is
  refused then, and so is a restart: a build couldn't link it either.
  The same goes for a function that you remove while others call it, also if
  those were removed too and are still called themselves.
- **A removed function that may still run** goes on as it was, without later
  edits and new constants, if only a pointer leads to it, such as a callback. hcc
  says so with the save that removes or renames it: `new.cpp has no code for cb()
  any more, but it may still run as it was`. It does if a file still calls the
  function, a pointer to it is in the program's memory, or a thread is in it.
  That can be a pointer that is never used again. hcc leaves out destructors and
  code of libraries' headers, and doesn't see a pointer that is stored in another
  form.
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

A mistake and a new struct field also went as described above, and after a crash
the fix started the game again, as it did then. hotcraft needed no change for the
game itself. Its main loop calls a function for each
frame, as games mostly do.

`docs/demo/make.py` makes the recording in the README from a real run.

On Linux, the three edits of the recording work in an X11 window too, drawn with
OpenGL or without. `TestGameWindow` makes them in a window on a virtual screen
(Xvfb) and looks at the picture: the hero jumps higher than it ever did before,
the sky is an evening sky, and the hero wears a hat. All in the same process. It
hasn't been tried on Wayland or with a real graphics card.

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
needs. After a crash, and when a change can't be patched, it does the same as
`hcc run` with `-build`.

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
rest are refused. gcc 15 and clang 21 give the same numbers there, and gcc 15 also
when it compiles for x86-64-v3. With Apple's clang 21 it's 16 or 17 of the 19.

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
- What a compiler knows about a function in another file, it has from a header:
  `noreturn`, `noexcept`, `const`, the types of its parameters. hotcraft reads
  the declarations in the project's files itself. If one changes, old code that
  still runs and calls that function gets the same wait. `noreturn` and `noexcept`
  count at `-O0` too: there as well, the compiler leaves out what comes after a
  call that never returns, or what catches an exception. So do `ms_abi`, `regcall`
  and the like: old code puts the parameters into other registers.
- In its own file, a compiler sees without any declaration that a function throws
  nothing, even at `-O0`. If such a function gets its first exception, its callers
  get new code, and one that is running and couldn't catch it gets the wait. Calls
  of C functions, `new` and the standard streams don't count as exceptions here.
- If a function only computes a result, a compiler calls it once before a loop
  and keeps that result. A caller that is in such a loop would never see the new
  code, so the same wait applies to it. For a function in another file, that is so
  if a header declares it `const` or `pure`.
- A variable that the compiler left out, split or made a constant has no value to
  keep. An edit that needs one is refused.

With gcc, a pragma or an attribute can optimise single functions of a file that
is built with `-O0`; fmt's headers do so. hotcraft finds them by their code and
their debug information, and does the same checks for them. It compiles such a file
with `-fPIC`, which the build doesn't, so it can't see all that the program's own
code of these functions relies on. That's why they get new code as soon as a
function that they call does. If one of them runs forever, every change to what it
calls is refused. The rest of the file stays as it was.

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
  one. On both systems it passes the same tests as the library does on Linux.

It also keeps the variables that change what a compiler does, such as `CPATH`,
`SDKROOT`, `CCC_OVERRIDE_OPTIONS` and those that Nix's compilers read, and `PATH` for a
wrapper such as `ccache`. Where they differ from its own, hcc's commands start with
`env CPATH=…`. It shows the names of these variables, but not their values.

With or without that file, hcc leaves out the options that have a compiler write
more than its output, such as `-Wp,-MD`, `-save-temps` or `-ftime-trace`. The
build's own files stay as they are.

hotcraft reads the compiles, the archives and the links out of the recording. The
files of the program are those that its link leads to, so the checks of a
`configure` script and other programs of the same build are left out. If a file is compiled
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

## When hotcraft is killed

With `kill -9` hotcraft can't clean up, so the program must be able to go on from
any moment. These were tried on Linux x86-64:

| Killed while | What happens |
|---|---|
| nothing is going on | The program goes on with the code it has. |
| it attaches | The borrowed thread finds its own way back. |
| the threads stand still (`ptrace`) | The kernel lets them go. Signals that had stopped a thread aren't lost. Calls such as `epoll_wait` only return early if hotcraft was still stopping threads: each one is prepared as soon as hotcraft sees that it stopped. |
| it waits for `hotcraft_frame()`, or holds a thread there | The agent lets the thread go. |
| a hook runs, or between the hooks and the patch | The hooks after the patch used to be left out, so whatever a "before" hook had locked stayed locked. Now the agent knows them beforehand and runs them. |
| the agent writes the jumps | They all get in. The threads may be running again by then, so on x86 a function first gets a jump to itself, which holds them until the real one is complete. |
| the agent stops the threads itself (signals) | The agent finishes the patch and lets them go. |
| it leads a running loop to its new code | The loop goes on in the old code or in the new one. |
| a crashed thread waits for a fix | The program ends with its crash. |
| a restart without a build prepares the new process | Both go on: the old one, and the new one as it was built. |
| `hcc ran` counts | The jumps to the counters stay, and work. |
| the `-build` command runs | It goes on, and the next hcc waits until it has ended. |

Two gaps are left on x86, each a few microseconds long. No test has hit them, but
the program could crash:

- The threads go on between hotcraft's last request and the first jump, and one of
  them is inside the first 5 bytes of a function that is replaced for the first
  time.
- A function begins in the last byte of a cache line, so the jump to itself can't
  get in as a whole.

The agent keeps a note in the program: which hcc it was, and when it patched what.
`hcc attach` reads it from outside, before it touches anything. A library that was
patched can't be edited any more, but the program and other libraries can.

## Linux arm64

All tests run in CI on a real machine with Ubuntu 26.04, with gcc 15 and with clang 21. They
ran on an emulated machine before. What only the real one showed, all of it fixed:

- **A search for pointers could take minutes** in a program with ThreadSanitizer. That
  reserves terabytes and uses little of them, and the agent read pieces of it. It now asks the
  kernel which pages exist. How large the pieces are is chance, and differs from start to
  start. That helps any program that reserves a lot, on x86-64 too.
- **The list of a thread's calls ended early** at a call whose frame has an unknown size. hcc
  says so now.
- **After a crash, the save with the fix was refused** if it changed a constant that the
  crashed code uses. hcc took the kernel's copy of the registers for a stored pointer.

Kernels from 2026 no longer tell a debugger the first argument of a call it interrupted, and
letting go of a thread that makes a call ends that call. So hcc reads the argument before it
stops the thread, has it make the call again, and lets go of it once it waits there.
`TestWaits` and `TestRepeat` check that.

`hcc attach` borrows a thread there as on x86-64, with three differences. Only the return
from a signal handler sets all registers at once, so the thread's way back without hcc is
made like one. It keeps the registers of SVE too if the thread uses them; one that uses SME
isn't borrowed. And the C library passes `read` and `recv` on without a trace on the stack,
so hcc goes by the system call there.

`tools/linux-arm64.sh` makes the emulated Ubuntu machine and runs tests there. It is slow,
but good for a look at a single test. Emulation can't show mistakes in cache flushing or
memory order.

Nothing has run with pages of 16 or 64 KiB yet.

## Windows: an experiment

Question: can hcc replace a function of a running, unmodified program on Windows? **Yes,** in a
build of Microsoft's compiler (14.44) and in one of clang-cl. The experiment was
950 lines of Go that shared nothing with hcc; [hcc's own code](#windows-the-running-program) has
replaced it since. It ran on
2 January 2027 on Windows Server 2025, x86-64, with debug builds.

Its test starts one small program and edits it 13 times while it runs, for each compiler with
three sets of options: the C library as a DLL, linked into the program, and with the checks
that Visual Studio turns on and Control Flow Guard. All of these went live:

- static variables keep their values, also those with the same name in two files, and one with
  a constructor isn't made again
- texts, a virtual function, a thread-local variable, new functions and globals, and functions
  of Windows and the C library that the program didn't call before
- exceptions through new code, caught by it and thrown by it, also of a new type

500 times in a row, a function was replaced while three threads called it all the time. None
of them ever saw anything else than the old or the new result.

| | Microsoft's | clang-cl |
|---|---|---|
| Compile, median of about 40 | 344 ms | 419 ms |
| All else until the change is live | 1.8 ms | 1.5 ms |
| Of that, the program stands still | 0.16 ms | 0.15 ms |

What we learned:

1. **Patching needs no agent in the program.** Windows lets another process of the same user
   get memory in it, write there, stop its threads, and start one. So `hcc attach` is the same
   as a start. What an agent does besides, such as waiting after a crash, wasn't tried.
2. **The PDB only has to say where the functions are.** Where a static variable is, the
   program's own code tells: the old object file names the variable at each place in it.
   That also finds those that the PDB doesn't name, such as the guard of a static with a
   constructor. If the code isn't the same, the experiment refuses.
3. **hcc's compile needs `/Z7 /Gy /Gw`,** so that it doesn't write into the program's PDB, and
   each function is on its own. The code stays the same.
4. **Exceptions need two things.** The tables for new code count from the start of the program's
   file, and the new code needs its own `_CxxThrowException`, as Microsoft's only knows types
   that are in a file.
5. **A `catch` block is a function of its own,** and what it catches is only in a table. Both
   have to be compared, or a change there is missed.
6. **Microsoft's compiler only numbers texts** (`$SG123`), so they are compared by what is in
   them. clang-cl, and Microsoft's with `/GF`, put that into the name.
7. **Control Flow Guard** ends a program that calls a function through a pointer which the linker
   didn't expect. Windows has a call to allow more of them.
8. **The linker can make one function of two that are the same** (`/OPT:ICF`, usual in release
   builds). The experiment notices that in the PDB and refuses.
9. **With the C library linked in** (`/MT`), only what the program already uses of it is there.
   Anything else has to come out of the library's file, or is refused, as here.

Not tried: changed structs, which hcc must refuse, optimised builds, DLLs of the program,
object files with very many sections (`/bigobj`, which Go's reader doesn't know), Visual Studio's
debugger, precompiled headers, ARM, virus scanners, which may dislike such access, and real programs.

**So it's worth going on, with Microsoft's compiler first:** most programs on Windows are built
with it, and clang-cl needed nothing of its own. The largest part is to teach hcc's own reader
and linker these files, with all that they refuse today. Finding changed structs should need
no PDB, as with `/Z7` the types are in the object files.

## Windows: object files and debug information

hcc's own code now reads what the compilers of Windows write: object files, also with
`/bigobj`, finished programs and their PDBs. hcc doesn't run there yet, so nobody can use it.

The debug information is translated into the form that hcc reads on Linux. So the checks for
changed structs, variables and functions are the same code for all systems. The tests passed
on 2 January 2027 on Windows Server 2025 with Microsoft's compiler (14.44) and clang-cl, with
debug builds. They edit a file, and compare the new object file with the old one and with the
PDB. Programs and object files with damaged bytes give an error, not a crash.

| Program | PDB | Open | Read one source file's part |
|---|---|---|---|
| The shell of SQLite, 2 files | 2.7 MB | 7 ms | 11 and 30 ms |
| One file with much of the C++ library | 3.8 MB | 8 ms | 28 ms |

What we learned, and what is left for the next items:

1. **Names depend on other code.** Microsoft's compiler puts the number of the block into the
   name of a static variable in a function, so an `if` before it gives it another name. The
   name of a lambda comes from a hash of what is in it and of the file's path. hcc has to match
   both in another way.
2. **The PDB has the short names** of static variables and functions, the object file the
   long ones. The old object file has to translate.
3. **With `/Zi` the types are in a PDB** beside the object file. hcc says so and refuses. Its
   own compile uses `/Z7`.
4. **Optimised code** is refused for now.

Not tried: an object file with very many sections from Microsoft's compiler. The one in the
tests comes from clang, in the same form.

## Windows: the running program

hcc's own linker now puts changed functions into a running program on Windows. What a
save does there is still missing around it: hcc doesn't know how such a program is built,
and has no `hcc run` there. So nobody can use it yet.

[`internal/winproc`](../internal/winproc) does all of it from outside, without an agent: it stops
the threads, sees in which functions they are, and lets the old functions jump to the new ones.
If a thread is just about to run the bytes of such a jump, it waits for a moment when none is.

The tests passed on 2 January 2027 on Windows Server 2025, x86-64, with Microsoft's
compiler (14.44) and clang-cl, in debug builds. They do all that the experiment did, with the same
three sets of options, and:

- an exception that new code catches and throws again, a new class that `dynamic_cast` has to
  know, and a new static with a constructor
- lambdas: a changed one, and one that comes before others. Changed captures are refused
- two functions that the linker made into one are refused

In 500 patches in a row, with three threads in the function all the time, the program
stood still for 0.5 ms each time (median), and at most 11 ms.

What we learned:

1. **Names change with edits nobody made.** A new block in a function changes the names of
   the static variables after it, and clang numbers lambdas through the whole file. hcc
   matches them as on other systems. Microsoft's compiler names a lambda after what is in it, so only a changed
   one has a new name.
2. **The PDB and the object file name the same variable differently.** hcc pairs them by the debug
   information that the object file has too.
3. **If a library function isn't in the program, hcc takes it from a loaded DLL.** When two DLLs
   have it and hcc can't tell which one a new build would use, it says so and wants a restart.

Not there yet: programs that forbid new code (Arbitrary Code Guard), which are refused, new
thread-local variables, also refused, optimised builds, DLLs of the program, and ARM.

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

## Did the patch have an effect?

A second after a patch, hcc looks whether the new code was called, and says so if
not. That is how you notice that a function only runs at startup.

- **How it knows:** each patched function has a byte that its first call sets. The
  jump to the new code goes through a few instructions that check it. The byte is
  written only once, so threads that call the function all the time don't disturb
  each other. No second pause is needed.
- **What it costs:** nothing that could be measured, although the check stays in
  place. This is one call of a function that adds two numbers, the
  best of 15 runs on a busy machine:

  | The old function jumps to | One thread | Four threads |
  |---|---|---|
  | the new code | 1.1 ns | 0.9 ns |
  | the check, then the new code | 1.0 ns | 1.1 ns |
  | a counter as `hcc ran` uses, then the new code | 10.4 ns | 10.5 ns |

- hcc asks the program once a second, only while there is a function that hasn't
  run.
- **Copies:** a header's static function has a copy in each file, and compilers
  make special versions of a function or put it into its callers. If one of them
  ran, the function did.
- **Loops:** a function whose running loop went on in the new code counts as run.
  If it goes on with its old code, hcc says that instead.
- **Old data:** a call that is running can have a pointer to a constant that the
  patch replaced. hcc looks at the stacks of the threads and names the function.
  If that is `main` or what a thread was started for, it won't be called again, and
  the change is refused before anything is patched.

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
  other 4 bytes are what a breakpoint is, so one more changes nothing. So does a
  jump into a running loop, if one of its bytes is where another line of the old
  code begins. In a `-no-pie` program such a jump would lead to below address 0. There
  the last byte is another one, and if an instruction of the old code began in it,
  the jump gets one or two bytes in front that do nothing. Breakpoints can be set,
  hit and deleted before, between and after patches in any order.
- **Otherwise it refuses:** if there is a breakpoint where the jump must go, such
  as at the first byte of an optimised function, hotcraft says so and changes
  nothing.
- **A stopped program isn't killed:** saves wait until it goes on, and so does a
  restart with `-build`.
- **Pausing threads:** a program can have only one tracer. While a debugger is
  attached, hotcraft pauses threads with signal 33, which gdb and lldb pass on
  without stopping.

What doesn't work:

- **`step` from a caller into a patched function.** The debugger waits for it at a
  line of the old code, which doesn't run any more, so the program just goes on.
  Set a breakpoint in the function instead. In gdb it works if gcc built the
  program: after `step` at the call, two more lead to the first line.
- **gdb stops twice** at `break FUNCTION` if gcc built the program: first in front
  of the jump, where the parameters have no values yet, then in the new code.
- **Some variables of a loop that moved,** if gcc built the program: when a
  variable's place needs more bytes than the debug information has for it, gdb
  says "Asked for position 0 of stack" and lldb "Stack empty after evaluation"
  instead of its value.
- **lldb stops twice** at a line of a lambda if the loop around it was moved: first
  at the next line of the function around it. That code is a patch of its own,
  without the lambda, and lldb takes the nearest line there.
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
- **A breakpoint on an old line can still crash the program in rare cases.** It takes
  one that is set after the patch, on a line that began under a jump, where hotcraft
  had no better jump:
  - in a `-no-pie` program at the start of an optimised function or in a loop that
    hasn't gone on in the new code yet, if several lines there have an instruction of
    only one byte
  - in any program, if more than 32 patched functions had only a `return;`
  - in any program that has no free memory where the jumps could lead: neither 820 MB
    below the code nor in 63 places up to 1 GB above it

  hotcraft knows it when it writes the jump, and says once which lines these are.
  [What you can do](restart.md#debugger)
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
  are in, 5 seconds at most, and nothing waits before the first save. What is
  compiled already goes in at once, also while a slow file of another save is
  being compiled. The program only waits for a compile if the library lacks
  changes that hcc hasn't compiled yet: just after a restart, or when hcc sees
  the library for the first time. hcc says so then. If that takes longer than the
  5 seconds, the library runs its old code until the patch, which hcc says too.
  It gets the versions that the program runs, not what is on disk: with a
  declaration from a save that was refused or didn't compile, it read an `int`
  of the program as a `double`, and hcc called that patched. Now hcc says that
  the library lacks those changes too, and the next good save brings both.
- **After `dlclose`** the library's variables and patches are gone, as without
  hotcraft. A patch is dropped and made again if a library was closed while it
  was prepared, so no jump is written into memory that something else uses now.
  Many programs open and close several while they start, so hcc tries for up to
  3 seconds, with longer and longer pauses. Only then does it say that a restart
  is needed. Closing a library that something else still has open doesn't count.
- **Two modules with a function of the same name:** the loader takes one of them.
  hotcraft says why it doesn't patch when an edit changes only the other one, or
  when a function is new or gone and the loader would now take another. The same
  goes for two classes `Timer` with other code, one in the program and one in a
  library, if the edit changes or adds an inline function of one. hotcraft goes on
  with both if it can't be sure that the loader would take one: with `-Bsymbolic`,
  in a library that only other libraries need, or if both are in headers of the
  same file name, which may be copies. It notices `-Bsymbolic-functions` if the
  library calls a function that it exports itself.
- **New inline variables,** static variables of inline functions and templates, and
  the tables that describe a class are there once in memory if a new build has them
  once, and otherwise in each module. The program and the libraries that it's linked
  with share them. A plug-in shares those of the program only if the program exports
  them, because of `-rdynamic` or because one of those libraries has them too. Two
  plug-ins share what gcc marks as unique. clang doesn't mark it, so each has its
  own. As without hotcraft, a plug-in then stays in memory after `dlclose` if
  another one uses such a variable of it. hcc refuses what it can't tell: libraries with
  `-Bsymbolic`, one that only other libraries need, and all plug-ins on macOS. It
  doesn't see a linker script that hides only some names. In 80
  random mixes of modules, link options and saves on Linux x86-64, 71 gave the same
  copies as a new build, and hcc refused the other 9.
- **Exceptions** pass through old and new code of the program and all libraries, in
  each mix. With `-static-libgcc`, a program or library has its own copy of the code
  that looks for a function's callers, and each copy has to know the new code. hcc
  finds `__register_frame` in the symbols of each file, also of libraries that are
  loaded later and of those that a fork loads itself. It refuses to patch one that
  has such a copy without that name. In a library of somebody else that is
  stripped, it can't: an exception that it throws through new code ends the
  program. hcc names each such library that it recognises, with the first patch or when it is loaded. It
  is stripped, has tables for exceptions, asks the loader for the list of modules, and uses
  no unwinder of another library. Of 3,266 libraries in the system folders of the test machine,
  this names one, and that one does have its own (`cygrpc.so` of Google Cloud's tools).
  LLVM's libunwind wants one entry at a time instead of a list, on Linux too.
- **The address of a new inline function** is the same in all those modules too.
  Constants have one address in each. So has a function that a patch added and
  that a library built later has as well: that matters only if they compare it.
- **Thread-local variables** of a library loaded later have no fixed place. Patched
  code asks `__tls_get_addr` for all of them on x86-64, and the agent on arm64. That is
  a little slower than what the compiler makes for a program.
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

## Large projects

hcc used to look at every file 50 times a second. Now the system names the files
that change, and hcc looks only at those. Both ways on generated C programs
(Linux, gcc, 4 cores that were very busy with other work, so all times are long):

| Program | | Start | Idle load | Save noticed | Save live | Memory |
|---|---|---|---|---|---|---|
| 5,000 sources, 5,000 headers | before | 2 min 6 s | 45 to 63% of a core | 123 to 249 ms | 356 to 493 ms | 62 MB |
| | now | 2 min 51 s | 0 to 0.4% | 42 to 124 ms | 180 to 240 ms | 73 MB |
| 20,000 sources, 20,000 headers | now | 20 min 48 s | 0.2% | 347 to 704 ms | 1.4 to 3.5 s | 262 MB |
| 8 sources, 40,000 headers | before | 1 to 2 s | 44 to 64% | 344 to 511 ms | 0.8 to 1.6 s | 50 MB |
| | now | 2 s | 0 to 0.4% | 110 to 207 ms | 0.5 to 0.8 s | 79 MB |

"Noticed" is the time until hcc says that a saved file isn't part of the program,
and "live" is until the program prints the new number. The idle load leaves out
the first 5 s, when hcc still prepares something. What to know about these
numbers:

- Nothing else happened in the folders around the project. In a `/tmp` where other
  programs made files all the time, the idle load was 1 to 3%.
- The load of the machine changed between the runs, so the start times don't show
  which way is faster. Both compile the same.
- The old way wasn't measured with 20,000 sources.
- The new way with 5,000 and 20,000 sources ran before the last change, which
  has hcc look at every file once more per save. The last two rows include it.

On an Apple M3 Pro with macOS 27.2, 5,000 sources and 5,000 headers: start 4.6 s,
idle load 1.2%, a save noticed after 34 to 45 ms and live after 0.5 to 0.7 s, and
199 MB of memory at the end. The idle load is above the goal of 1%: every 2 s hcc
looks at all files, in case the system missed one.

To repeat it (building 5,000 sources took 3 minutes on that Linux, and 20 s on the
Mac):

```bash
HOTCRAFT_LARGE=5000 HOTCRAFT_WAIT=30m go test ./e2e -run TestLarge -v -timeout 60m
```

- **hcc compiles every source once,** to compare saves with. That goes on in the
  background after the [start](#fast-start), so a save soon after it waits.
  OpenTTD 16.0 (C++, `-O0`, 494 files to compile) had about 100 of them left after
  83 minutes, when the run was stopped. That was two compiles at a time with low
  priority, on 4 cores with a load of 28 to 45 from other work.
- **Linux** has inotify. hcc watches the folders on the way to each file, and also
  where symbolic links lead.
- **macOS** has kqueue. The other choice was FSEvents, which needs no open files.
  But it calls back into the program, which takes cgo, and it tells of a change
  only after a delay. With kqueue, each file and folder that hcc watches is an open
  file. If the limit is reached (`ulimit -n`, `kern.maxfilesperproc`), hcc checks
  the rest itself.
- **Some changes come without an event,** for example a write through a memory
  map, or by a second name (hard link) that a file got meanwhile. So hcc still
  looks at all files every 2 s, or less often if that takes more than 1/200 of
  the time, but at least every 30 s. Once it finds that a save had no event, it
  checks the files of that file system all the time and says so.
- It also checks all the time, up to 50 times a second as before, on network drives
  and folders shared with a virtual machine, and where the system's limit for
  watches is reached. It says so in the last case. With many files it does that
  less often, to use about a sixth of a core at most.
- If more files change at once than fit in the system's queue, hcc looks at all of
  them once and says so.
- An event comes a moment after the change. So hcc also looks at every file itself
  after a compile, before it patches: a save during the compile must not get in by
  half.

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
- It runs before the changed functions go live, so one that calls a changed
  function through another is refused. clang 21 can also compile a function that
  nobody touched in another way, after an edit elsewhere in the file. For
  functions of the C++ library, such as those of `std::string`, that is fine:
  the program's copy does the same.
- If it crashes or throws, the program ends, as it would at the start. If it
  takes more than 10 seconds, nothing is patched; the next save looks again.
- A changed initial value that code computes still needs a restart, and so does a
  change to a lambda or a static function that only computes one: it has run already. So does
  removing a global with gcc, unless that undoes a change.
- A function with the attribute `constructor` or `destructor` can't be added: it
  would never run. A removed `destructor` function is refused too, as it still
  runs at exit.

The loader can't add thread-locals to threads that run. Each thread gets a block
of memory for the new ones when it first uses one. On x86-64, patched code calls
the agent for them instead of `__tls_get_addr`. On arm64, the variable's
descriptor names the agent's function instead of the loader's. There is room for
256 KiB, which the program and its libraries share. New thread-locals are still refused on
Linux in optimised files and with a `tls_model` of their own, and in libraries if they are
`inline`. After a restart without a build, the program can't reach a new one of a library:
hcc builds then.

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

## How projects are set up

hotcraft compiles with the project's own options and adds a few. That isn't
enough for everything that a build system sets up. It never writes into the
build folder.

**Precompiled headers** of the project are of no use to hotcraft: they are made
with other options, and still hold the old text of a header that was saved. It
makes its own, one for all sources with the same options, and makes it again
when a header in it changes. gcc also takes a `.gch` without a word when a
source includes that header first. hotcraft keeps it from doing so.

A small CMake project whose precompiled header has large standard headers, the
middle of three saves, on a busy machine:

| Edit | hotcraft, gcc | own build, gcc | hotcraft, clang | own build, clang |
|---|---|---|---|---|
| a function in a source | 0.4 s | 1.5 s | 0.2 s | 1.0 s |
| a header inside the precompiled one | 7.9 s | 8.5 s | 3.9 s | 6.5 s |

**Unity builds** need nothing special: each unity file is one source, and an edit
to a file in it is an edit to that source. With 8 files of 30 functions in one, a
save took 3.0 s with gcc and 3.1 s with clang. The project's own compile of the
file took 2.7 s and 3.0 s, its build with the link 3.7 s and 2.9 s. hotcraft's
own part was under 0.1 s. Since then, hotcraft can compile
[only a part](#parts-of-unity-files).

**C++20 modules** work the same way: hotcraft compiles the interfaces itself. An
edit to one reaches every file that imports it, also through another module.
Who imports what comes from the files that CMake writes for the compiler, or
from the sources. gcc 13 and 14 and clang 18 have run.

**Sanitizers.** gcc's AddressSanitizer insists on being the first library in the
program, and ended it because of hotcraft's. hotcraft turns off that check
alone (`verify_asan_link_order=0`): its library replaces nothing, and mistakes
in patched code are still found, also those that only the replaced `malloc` and
`strcpy` can see. If a program ends before hotcraft has connected to it,
hotcraft says so.

**Names of patched functions** (Linux). `perf` finds the names of functions that
come from no file in `/tmp/perf-PID.map`, where JIT compilers put theirs.
hotcraft writes one after the first patch, which only the user that the program
runs as can read, and removes it when it ends or starts the program again, so
`perf report` has to run before that. If something else is there, such as the
map of a JIT compiler or a link, hotcraft leaves it alone. Forks get theirs with
the next patch. Tried with perf 6.8.

Sanitizers look only at files. In a program with one, the memory for a patch
comes from a small file with the names, in hotcraft's temporary folder. The
sanitizers of clang 21 and gcc 16 only know the files that `dl_iterate_phdr`
lists, so hotcraft's library adds this one to the list. A report then names the
function if the sanitizer can read names itself or finds `llvm-symbolizer`. It
always prints the name of the file, which hotcraft calls after the function:
`(/tmp/hotcraft-…/scale(int)+0x1023)`, or `scale(int) and 2 more` if a save
changed more. After `hcc attach`, newer sanitizers don't see that list. If the file can't be used, for
example because the folder allows no programs (`noexec`), the patch works, and
reports have no names. `-v` says why.

## Small changes to gcc's test programs

Does a patched program do the same as a fresh build of the same source? A script,
which isn't in this repository, took a third of the programs in gcc's own C and C++
run tests, not all of them with each compiler. It ran each under hcc without
optimisation and saved four small changes to it, one after the other: another
operator or constant, a dropped statement, a new static or function. After each save
it compared what the program does with a fresh build. All on x86-64 Linux:

| | saves | patched, same | no patch, same | refused | doesn't compile | hcc said that a value was kept | differs |
|---|---|---|---|---|---|---|---|
| gcc 13.3, C | 1,064 | 838 | 168 | 36 | 12 | 6 | 4 |
| gcc 13.3, C++ | 964 | 736 | 129 | 48 | 39 | 6 | 6 |
| gcc 15.2, C | 1,044 | 814 | 167 | 31 | 23 | 8 | 1 |
| gcc 15.2, C++ | 1,484 | 1,070 | 260 | 96 | 46 | 10 | 2 |
| gcc 15.2 with AVX, C | 1,084 | 861 | 167 | 30 | 17 | 5 | 4 |
| gcc 15.2 with AVX, C++ | 1,000 | 766 | 133 | 49 | 40 | 6 | 6 |
| clang 18.1, C | 1,036 | 783 | 190 | 44 | 10 | 7 | 2 |
| clang 18.1, C++ | 896 | 681 | 131 | 26 | 52 | 6 | 0 |
| clang 21.1, C | 2,216 | 1,681 | 388 | 97 | 33 | 15 | 2 |
| clang 21.1, C++ | 2,308 | 1,667 | 410 | 89 | 124 | 15 | 3 |
| **All** | **13,096** | **9,897** | **2,143** | **546** | **396** | **84** | **30** |

The 30 that differ:

- 6 were a mistake: patched functions had another `__FILE__` than the build gives
  them. It is fixed, and the same changes to these programs are right now. The
  table is from before that.
- 4 change a constructor that had only run for global objects, before `main`. hcc
  says of such a function that it hasn't run since the patch, if the program goes on
  for a second; these end at once.
- 20 have no right result, each checked with a sanitizer, valgrind or other options:
  - 8 (`pr49712.c` and `pr83298.c` with four compilers): a loop now counts down
    until an `int` overflows. That takes almost 5 s as built and 2 to 3 s with hcc's
    options, and the script stops a program after 4 s.
  - 6 (`except-1.C`, three changes with two compilers): it throws out of a signal
    handler and needs `-fnon-call-exceptions`, which the script leaves out. Without
    it, a fresh build aborts, and one with only `-fPIC` more doesn't.
  - 5 (`pr64242.c` twice, `pr109925.c`, `pr90025.c`, `va-arg-20.c`): the change makes
    it read memory that was never set.
  - 1 (`return-8b.C`): it reaches `__builtin_unreachable()`.

An earlier version, with another third of the tests, had two more mistakes, both
fixed: a pointer that a patch made to a changed function led to the older code, and a
nested function's jump to a label of the function around it went to the old copy.

gcc's nested functions get the address of the frame of the function around them. If
that one changes, hotcraft leaves the old nested ones in place for its old code and
gives the new code its own; otherwise an old call would go on with a frame that the
new code doesn't fit. If only the nested one changes, old code gets it too.

## Known limits

- **A header saved in the first seconds may be refused** if hotcraft hadn't
  compiled a file that uses it, and only the compiler can tell that it does: the
  name comes from a macro. The old text is gone then. `-build` helps.
- **A new header that hides another one** of the same name, because its folder
  comes first, goes into all files that include that name, and so does one that
  `__has_include` asks for. If only a macro names it, hotcraft doesn't notice, and
  such a file keeps the old header until you save it.
- **A deleted header** counts as a save after 0.2 s. If what uses it had an
  object file that is gone too, the build was only cleaned, and hotcraft waits.
  It looks every 2 s which object files there are. If nothing replaces the header
  and it comes back in another folder, that goes in with the next save.
- **Commands that aren't those of the build** show if they change a file's code, a
  variable's size or a struct that its debug information has. If a file looks
  the same either way, hotcraft can't tell. Its edits are refused if it has a
  struct from a header that another file shows to be laid out otherwise in the
  program. Without `-g`, a common header is enough. A macro with another value
  isn't noticed there. Not compared: a function with `__TIME__` or `__DATE__` in its
  code, and files built with `-mbranches-within-32B-boundaries` or
  `-mtls-dialect=gnu2`. In an optimised file, these count as other code.
- **Memory that only a `void*` or a pointer to a base class leads to:** hotcraft
  compares types by their names. It sees that a struct changed, and that a `typedef`
  or `using` stands for another class, if the two are laid out differently or have
  virtual functions. It says "patched", and new code can read old memory in the wrong
  way, if
  - the code itself, or a macro, names another class than before;
  - with gcc, the name is an alias template (`template <class T> using`), or is
    declared in a class that the file doesn't use otherwise;
  - the name stands for a number (`typedef float Real`);
  - a file uses the struct only in `offsetof` or `sizeof`, and no other file uses it
    normally. Compilers leave it out of the debug information then.
- **A program built with `-gdwarf64`** is patched like one without `-g`: hotcraft doesn't
  read which source files its debug information has.
- **A program without debug information** doesn't show that it was built from a file
  before `compile_commands.json` had it. hotcraft takes that file for a new one.
- **Another calling convention** (`ms_abi`, `vectorcall` and the like) is only noticed in
  declarations in the project's own files, and only under the names that gcc and clang
  have for it.
- **The same class, copied into a file of the program and one of a library,** can be
  refused without need if the two files are built with other options, such as `-O2`.
- **Odd files as libraries:** `hcc attach` doesn't wait for a pipe or read a huge file.
  `hcc run` checks for a pipe too, but not against a file that is swapped at that
  very moment, and it has no limit for the size of a `.dwo` file. A program that
  handles its own page faults (`userfaultfd`) may make hotcraft wait.
- **A start script** (`-exe`) reaches the program only if the program inherits
  the environment: `sudo` and `env -i` don't pass it on. On macOS, neither do
  the system's own shells, so hotcraft refuses scripts for them.
- **A generated file that you edit by hand while the build compiles what uses it**
  may be missing in the program, without a message. That only concerns files
  that say at their start that nobody should edit them.
- **Modules:** header units (`import <vector>;`) aren't supported, nor is clang
  with `--precompile` as a step of its own. An edit that imports another module
  restarts the program. A new file that exports one needs a command in
  `compile_commands.json`, or a build.
- **Names of patched functions:** sanitizers show the function, but not the line.
  A program that prints its own stack (`backtrace_symbols`, `dladdr`) gets an
  address only. So do `sample`, Instruments and sanitizers on macOS, which
  doesn't run code from a file without a signature. In a fork, sanitizers only
  know functions that were patched before the `fork`, and `perf` knows none until
  the next patch.
- **Sanitizers:** AddressSanitizer doesn't notice when code goes past the end of a
  global that came with a patch. It keeps the address of each global, so
  most new values of constants with a name need a restart. With clang and the
  address or thread sanitizer, so does a new global that code has to set up,
  such as a `std::string`.
- **A library that needs a restart is used until then.** When one is loaded that
  hotcraft can't bring in line with the program, such as one with another layout of a
  struct, hotcraft says that a restart is needed. Until the new build is ready, the
  program goes on with the new library and the old layout, as it would without
  hotcraft, and can show wrong values or crash. Without `-build` it stays that way
  until you restart it.
- **Recording a build** misses compilers that are linked statically (Linux) and
  builds that throw away the environment. On macOS it also misses a compiler that
  is called by its path, as CMake does, and one from a folder that the build
  itself adds to `PATH`. CMake makes a `compile_commands.json` with
  `-DCMAKE_EXPORT_COMPILE_COMMANDS=ON`. A folder that `cmake` or `configure` sets
  up during `-build` on macOS remembers hotcraft's link as its compiler; it goes
  on working as long as `hcc` and the cache folder are there.
- **Recording a build with a compiler whose name hotcraft doesn't know:** backslashes in
  quotes in a response file (`@file`) are read as clang and gcc up to 14 do. If it is
  gcc 15 under another name, a constant from such a file can get a wrong value.
- **"What ran?" lists calls.** A function that was already running, such as `main`,
  isn't in it. In an optimised build, neither are functions that the compiler copied
  into their callers. In patched code, a function that calls itself may count only
  once. On arm64 the count can be a little too low when several threads call a
  function at the same moment.
- **Linux: a patch restarts some timeouts.** `epoll_wait`, `semtimedop`,
  `sigtimedwait` and sockets with a timeout wait their full time again after a
  patch. `poll`, `select` and `nanosleep` keep the time that was left, unless the
  thread restricts its own system calls (seccomp): the kernel would go on through
  a call that such filters seldom allow.
- **Linux: a patch can cut a call short that has done a part of its work**, as a
  debugger or Ctrl-Z does: a long `write` to a pipe, `send`, `recv` with
  `MSG_WAITALL`, `getrandom` of more than 256 bytes. It returns how much it did. A
  program that calls it again for the rest doesn't notice.
- **A coroutine that a signal handler switched away from** isn't on any thread's
  stack, so hotcraft can't see it. If the signal came in the first bytes of a
  function and that function is patched before the coroutine goes on, the program
  crashes.
- **Linux without `ptrace`:** a program that gave a thread an alternate stack for
  signals and has freed that memory since can crash at a save, because hotcraft's
  signal runs there too.
- **Linux without `ptrace`:** if a debugger is attached, or a container forbids
  `ptrace`, hotcraft pauses threads with a signal and says so. Waiting
  calls then return early (`sigwaitinfo` without a time limit only if the thread
  begins to wait at that very moment), a thread that blocks all signals without the C library
  makes the patch fail, many saves of optimised files are refused, and changed structs need a
  restart in spite of [hooks](hooks.md). hotcraft then can't say either which
  functions still run their old code.
- **Linux without `ptrace`:** a program that sets its own handler for signal 33 with a
  raw system call is patched, and its handler still gets its own signals. If it sets
  that again during a stop, the handler can get one of hotcraft's, and the patch takes a
  second longer.
- **Linux without `ptrace`, and small stacks:** the signal takes about 4 KB of the
  thread's stack (12 KB if the program uses AMX), or of the one that it has for
  signals. The main thread gets one from hotcraft. hotcraft refuses if another thread
  waits where there isn't that much room. But the system doesn't tell where a
  thread is that runs: on a small stack of the program's own (a fiber) without
  `sigaltstack`, it can crash, or damage what lies below that stack. The same goes
  for a thread that waits on one in the middle of other memory, as from `malloc`.
  If the stack for signals is too small for this (`MINSIGSTKSZ` is only 2 KB), the
  program ends. If the program gave its memory back without `SS_DISABLE`, the
  program ends too, or the signal overwrites what is there now. Any other signal
  that uses that stack does the same.
- **Linux without `ptrace`, and a program that replaces itself with `exec`** in the
  same moment as a patch: the signal can come too late and end the new program. A
  process that the program forked is safe from that.
- **Linux without `ptrace`, and file numbers:** the agent opens a few files of its
  own during a patch. A program that closes file 0 and counts on the next one
  getting that number can get another one in that moment. In a process that the
  program forked, the agent first waits up to 0.1 seconds for the thread to
  stand still.
- **`hcc attach` refuses** programs that are statically linked, stopped or held
  by a debugger, that restrict their own system calls (seccomp), that run with a
  shadow stack (CET, or GCS on ARM), that use musl or ThreadSanitizer, that were patched
  before, or whose file was built again since they started. No machine with a
  shadow stack was there to try: that check is only tested on the text the
  kernel writes. It needs Linux 5.6 (6.9 if the
  program's main thread has ended) and glibc 2.34. With an older glibc, a
  program linked with `-pthread -ldl` should do too, but that hasn't been tried.
- **What an attached program can do to hcc:** hcc reads the files of its libraries
  before the program stands still, and only regular ones. If such a file is on a
  network that doesn't answer, hcc waits, the program doesn't, and Ctrl-C ends it.
  The program stands still for about 3 seconds at most while hcc follows its calls,
  also if its tables are damaged. For a compiler with 32 MB of code it was 0.5 ms
  (7 ms at most), and 0.17 seconds (0.4 at most) with 6,400 nested calls, measured
  on a busy machine.
- **Attaching leaves a little behind:** one open file and one copy of the agent
  stay in the program, and `dlclose` doesn't unload your libraries any more. The
  next `hcc attach` uses that copy again, unless new code ran from it: a patched
  library or `hcc ran`. Then it stays with its 64 MB of address space, as
  something may still use them, and a new copy comes. After about 60 such times,
  the memory near the program is full and `hcc attach` asks for a restart.
- **If hotcraft is killed while threads stand still,** calls such as `epoll_wait`
  return early on Linux arm64. On x86-64 they go on waiting, unless hotcraft was
  still stopping threads: those that it hadn't prepared yet return `EINTR`. That
  takes milliseconds, so it is rare. Only a second process could avoid it, one
  that does the stopping and isn't killed along with hotcraft.
- **Linux with `ptrace`, and signals that the program ignores:** the
  kernel drops those, such as the one for a child process that ended, but not
  while a thread is traced. Then they end waiting calls of threads that still run.
  So the main thread and those with child processes stop last, and all go on at
  the same moment. What is left: `epoll_wait` can return `EINTR` if several
  threads start processes and wait there themselves, or if a thread starts
  while the last ones are stopped. With four such threads and 17 children for
  each pause, that happened in about 1 of 70 pauses. During `hcc attach`, and on
  Linux arm64, the threads go on one after the other, so it is less rare there.
  With glibc 2.43 (Ubuntu 26.04), a program that calls `fork` gets such an `EINTR`
  without hotcraft too.
  They also go on one after the other if the kernel was built without
  `CONFIG_PROC_CHILDREN`. There, a program that asks for a signal when its parent
  ends (`PR_SET_PDEATHSIG`) can get it after a patch in the same moment as an `exec`.
- **New parameters or another result type of `main` need a restart:** nothing calls
  it again.
- **Lambdas:** adding, removing, moving and changing them goes live. A closure
  that exists runs its lambda's new code, or keeps the old code if the lambda
  was removed. Refused are other captures or parameters, and several changes in
  one function that leave it unclear which lambda is which, such as two constants
  that change places. Two saves often work then. A lambda replaced by another with
  the same captures and parameters, in the same place, counts as changed. In an
  optimised file, only the code of a lambda can change: adding, removing or moving
  one is refused, because such a file doesn't have the code of each. If several of
  a function change in one save, the source must show that each stayed in its place.
- **A coroutine that waits keeps its old code until it ends.** Its frame has the
  addresses of its functions, and its variables where those expect them. So hcc leaves
  them as they are, and gives new copies of all of them to the coroutines that begin
  after the save. hcc doesn't move a waiting one to the new code, even if its frame looks the
  same: a variable that the new code sets before the place where it waits would have no
  value. It can't see whether one still waits either. In an optimised file, old code may be
  fitted to what it calls, so a later change of such a function is refused. That was
  tested with gcc 13 and clang 18 on x86-64, at `-O0` and `-O2`. Other versions of
  them, and clang for arm64, were only tested with object files.
- **Some edits of a function that never returns need a restart,** see
  [Functions that never return](#functions-that-never-return). Moving the loop's
  body into a function of its own makes all of it editable. In an optimised
  build every edit of one needs a restart, and its loop can hold a copy of the
  function you edit. hotcraft then names the loop as what still runs its old code.
- **New parameters or another result type are refused** for a function that is
  passed around as a pointer: something may still call it the old way. The same
  goes for one that code without a known source uses, and for one that a library
  or `dlsym` may have found by its name. A variable or member that points to
  functions can't get another type: the program has old functions in it.
- **hcc doesn't see that a function has run** if only a child process that the
  program forked has called it. A function with new parameters counts as run as
  soon as one that was patched with it, or later, has.
- **A save waits if a header changed that another file has in its old version**,
  because that file doesn't compile or was refused. Otherwise new code could read an
  `int` as a `double`. Only the contents count, so the save goes in when the header
  is as it was. But a new comment in the header makes others wait as well, and a
  `#define` that both files have on their own isn't noticed.
- **A constant can't change while the program keeps a pointer to it** in a
  variable, on the heap, or in a call that lasts as long as its thread, such as
  `main`: that pointer would lead to the old one. hotcraft looks through the
  program's memory and refuses. That is also so if `main` fetches the pointer
  again in each round of its loop, since hotcraft can't tell. If the pointer is
  in a thread with an optimised function, or in a coroutine or fiber with a
  stack of its own, it refuses as well. Other calls that are running go on with
  the old constant, and hcc names them a second after the patch.
- **A constant table with fewer rows keeps the room of the old one**, filled with
  zeros: the program may have an index that it got from the longer table. After a
  restart, that room is gone. On macOS a table can't change its length
  yet: a Mac's files don't say how large the other variables are.
- **What that search can't find:** a pointer that is stored as something else,
  such as an offset, a number with fewer than 48 bits or in encrypted form, and
  one that only points to the end of the constant. It would lead to the old
  constant, and hotcraft doesn't say so. It does find a pointer in a packed
  struct, and one with a tag in its upper 16 bits. The program runs on during the
  search, which took 0.8 s of processor time for a heap of 1 GB.
- **More functions than needed count as changed after an edit of a text**, if gcc
  doesn't say where one ends and the next begins. All functions of the file that
  use such a text are patched, since each might read it. With gcc, that is so for
  texts with a zero in the middle and unnamed tables, and for all texts
  with the address sanitizer in an optimised build. If one of these functions sets
  up a global, the save needs a restart. If one is running, its loop may not be able
  to go on in the new code.
- **A variable can't get new memory while something still needs a pointer to the
  old one**, for a struct that the program [carries over](hooks.md#pointers-to-variables-with-new-memory).
  For a call that runs, hcc works out from its code and debug information whether
  what lies in its frame is used again. That matters: a constructor that ran before
  `main` leaves the address of its object where `main` has its variables later.
  Where hcc can't be sure, it refuses.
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
    them. hotcraft goes by its name: COUNT, MAX, LAST or NUM as a word, such as
    `STATE_COUNT`;
  - a struct gets another `alignas`: the program's objects may be at an address
    that doesn't fit;
  - a variable becomes thread-local or stops being so, and a constant that can be
    written now, since one of its members is `mutable` for example;
  - a function that ran at startup (`constructor`), or that picks another one
    then (`ifunc`, `target_clones`), and functions that call those;
  - a function that the linker made one with others, since their code was the
    same (`--icf`);
  - one of several functions in a section with a name, and a new, larger or
    moved variable in such a section;
  - the first use of a library's variable, such as `stderr`, in code that gcc
    optimised;
  - an alias that names another function or variable, or that has one of its own
    now, and calls that `--wrap` redirects;
  - a new function that a library has too, or that was only declared `weak`,
    if older code calls it;
  - one more or one fewer of several static variables with the same name in
    one function. Two that change places too: hotcraft compares the text of their
    blocks, or of the statements if a macro declares them. It goes on if one
    changed, or if the conditions in front of all of them are different and
    stayed. If the text isn't all in one file that can be read (an `#include` in
    the function, or a `#line` that leads to no file), the function can't change
    at all. Classes with methods that a function has in several blocks under one
    name count like such variables. hotcraft doesn't notice if a macro of a header
    has two such variables, and only its definition changes their order;
  - a function that puts addresses of its labels (`&&label`) into memory
    itself. A static table of them is fine;
  - a function in which a nested one (gcc) returns or goes to a label of it;
  - an inline function or a method that two files have under the same name, as
    with two classes `Timer`, each in its own `.cpp`. The program has one of the
    two, for both files. hotcraft doesn't see it for the constructors and
    destructors that the compiler writes itself;
  - a source in assembly or Objective-C.

  Most of these go in with a restart
  [without a build](#restart-with-the-changes); that section has the rest.
- Patched functions aren't counted by `--coverage` or `-fprofile-generate`, and
  the address sanitizer doesn't guard the space around new variables.
- **A source that isn't in `compile_commands.json`** keeps the constants and macros
  of a header, since hcc can't compile it. An edit of the header is refused if
  functions elsewhere change with it. If they were saved too, or only functions in
  the header change, the edit goes in and hcc names the file. A header that
  only such files use isn't watched.
- **`__FILE__` in a header that the project precompiles by a relative name** is the
  full path in patched functions. hcc often can't see how the build named it.
- **Constants that come with a patch can be written,** unlike those of a build. A
  program that writes to a new string literal goes on, and crashes once it is
  built and started again.
- hotcraft doesn't see what the program did with a number: after `#define SLOTS 4`
  becomes 8, memory from `malloc(SLOTS)` is still the old size, and a state that
  was saved as a `#define`d number keeps it.
- A file that `.incbin` reads is only watched if its name is in the source file
  as a string.
- A restart loses the program's state, and processes that it started are left
  alone: one that holds a port may keep the new program from using it.
- Only sources, headers, `compile_commands.json` and the files that its commands
  read options from (`@FILE`, `--config`, `-specs`) are watched. With `-build`, hcc also
  says so if a file that says how to build was saved, such as `CMakeLists.txt`, and builds
  at the next restart.
- New files are only found next to the known ones, and in new folders there. For
  others, `compile_commands.json` has to list them.
- Old code stays in the program's memory, as something may still use it. A save
  takes at least a page: 4 KiB, or 16 KiB on a Mac. hcc starts with 16 MiB for
  code, and with 4 MiB for a library at its first patch. At 80% it says so and
  reserves more, if some is free in reach of a jump: 2 GiB on x86-64, but only
  128 MiB on arm64, about 3,000 small saves on a Mac. After that it takes a
  restart. What a closed library didn't use goes to other libraries nearby.
  `hcc status` shows the use of each.
- **Ending hcc can take more than a second** while it changes the program, since
  that is never left half done: a [hook](hooks.md) has 5 seconds. A program that
  ignores the signal is killed after 3 seconds, or when you ask again. On a Mac,
  `hcc attach` lets lldb finish first, which has three minutes.
- Intel Macs aren't supported yet.
- **Linux arm64:** a call such as `epoll_wait` may rarely return `EINTR` after
  a patch, probably if it had only just begun. In theory it could also be
  repeated with the first argument of an earlier call. The compiler must know
  `-mno-outline-atomics`. With 64 KiB pages, 16 MiB are full after 256 patches.
- **A process that the program starts with `exec` isn't patched.** hotcraft names
  it if it runs the same executable, and says nothing if it runs another one. The
  agent takes its variables out of the program's environment, or it would be loaded
  into everything that the program starts.
- **Further instances that a start script brings** have the code of the last build
  for about a second, until hotcraft has patched them. It edits eight besides the
  first one. They all end up with the same patches, but not at the same instant.
- **An instance that hcc didn't start isn't patched** either, but named within
  about four seconds. hotcraft compares the times of the build and the sources
  for that, so it misses a build that began before the save and ended after it.
  On Linux it only sees processes of the same user.
- **A plugin that becomes `RTLD_GLOBAL` after it was loaded** (Linux): hotcraft only
  notices that at a later save. If it happens after a patch, or before hotcraft has
  first looked at the plugin, a patch can have another plugin use a different
  function, variable or class description than a new build would. To avoid this, give
  `RTLD_GLOBAL` at the first `dlopen`, or build and restart after such an edit.
  A save is also refused for no reason if the program itself has all the names that a
  plugin exports. And two libraries aren't known to belong together if one needs the
  other through a symlink in another folder.
- **A process that shares the program's memory** (`clone` with `CLONE_VM`, but not a
  thread) makes every patch refused for as long as it runs. In a container that
  forbids the system call `kcmp`, hotcraft goes by the amount of memory, and can
  take a process for one that was forked just now without the C library's `fork`.
- **Some forks can't be followed,** and are named after each patch: one that is
  in a PID namespace of its own, one made without the C library's `fork`, and
  those of a program with ThreadSanitizer. A fork has a second thread, so it
  can't create a user namespace. A program that goes into the background with
  `fork` has ended for hotcraft.
- **A library that a fork loads itself** has the code of its last build there.
  hotcraft names the fork when it patches the program's own copy, when the library
  was built with another version of a file that the program's code has now, and
  when new code uses a library that the fork doesn't have. Such a fork gets no
  later patches either. The fork's `dlopen` waits until hotcraft has looked, so its
  message comes before the library's functions run. Two cases remain: the library's
  constructors run inside `dlopen`, before anyone can look, and if hotcraft doesn't
  answer for 5 seconds, the fork goes on and is named later. hotcraft can't patch the
  library there: it knows one memory for each program, and the fork's own would clash
  with the program's next patches. If only the library's own source is newer, the
  fork is named too, but gets the later patches of the program's other code.
- Each `fork` takes a little longer, because the child gets a thread and a
  connection to hotcraft.
- `hcc ran` only counts in the program itself. After a `fork`, hcc doesn't say
  which patched functions haven't run: the fork may have run them.
- Programs that share one `hcc` get a save within milliseconds of each other,
  not at the same instant. A message on its way then can meet the new code.

## Running the tests

```bash
go test ./e2e
```

The tests of the game are skipped without CMake and SDL3, and `TestGameWindow`
also without Xvfb. CI has them all.
