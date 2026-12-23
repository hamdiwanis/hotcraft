# Spike results (2026-12-23)

**Verdict: go for `hotcraft run`.** An unmodified C or C++ debug build can be
patched while it runs, on macOS arm64 and Linux x86-64, with its state kept.
One criterion is still open: attaching to a program that is already running.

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
| 9 | Attach to a running program | ⏳ not tried | ⏳ not tried |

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
  612. Lambdas added, removed, reordered or with other captures are refused.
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

On Linux x86-64 with gcc 15, 11 of the 14 steps did what they should. The other
three were refused for causes that are fixed now, but the session hasn't been
repeated there. A save took 4.7 to 10.6 s on the CI machine. The debug build
made with clang 21 crashes there at the start, also without hotcraft, so it
couldn't be tried.

What it brought up:

- **Most edits were refused** because "code that runs at startup changed". A
  new string renumbers the functions that set up global objects. They are
  compared by content now, also through gcc's tables of string addresses.
- **"The program has no ___dso_handle"** (macOS) and **"no atexit"** (Linux):
  edits to functions with a static that is destroyed at exit, and any use of a
  hidden symbol, were refused.
- **Functions nobody touched were patched,** because compilers emit slightly
  different copies of an inline function per file.
- **"Patched", but nothing changed on screen:** a main loop never returns, so
  it keeps running its old code. hotcraft now says so a second after the patch.
  On Linux with clang this hint didn't appear in a test. The likely cause, an
  old return address left on the stack, is fixed, but not checked there yet.
- **Messages drew over the program's screen:** `-log FILE` writes them to a
  file.

## Known limits

- **Linux: a patch restarts some timeouts.** `epoll_wait`, `semtimedop`,
  `sigtimedwait` and sockets with a timeout wait their full time again after a
  patch. `poll`, `select` and `nanosleep` keep the time that was left.
- **Linux without `ptrace`:** if a debugger holds the program, or a container
  forbids `ptrace`, hotcraft pauses threads with a signal and says so. Waiting
  calls then return early, and a thread that blocks all signals makes the
  patch fail.
- **Adding a lambda to a function that has one is refused**, even when it
  would be safe. With clang, so are edits that renumber lambdas elsewhere in
  the file. hotgraft's matching by content is the model for improving this.
- **A function that never returns keeps its old code,** such as a main loop.
  Moving the loop's body into a function of its own makes it editable.
- Only the main program is patched, not its shared libraries.
- `-O0` is assumed, not checked: in an optimised build, inlined copies of a
  function would silently keep the old code.
- Two source files with the same name can't be told apart on Linux; hotcraft
  refuses to start.
- After a refused change, you rebuild and restart yourself.
- Patched memory is never freed (16 MiB for code).
- Linux arm64 and Intel Macs aren't supported yet.

## Next

1. `hotcraft attach PID`, through lldb on macOS and `ptrace` on Linux.
2. Rebuild and restart automatically after a refused change; warn about `-O1`
   and above.
3. Shorten the compile, which is nearly all of the wait in a real project.
   Precompiled headers may help: over half of btop's 2 s goes into parsing.
4. Build the SDL or raylib demo.

## Running the tests

```bash
go test ./e2e
```
