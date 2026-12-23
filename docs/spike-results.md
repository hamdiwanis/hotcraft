# Spike results (2026-12-23)

**Verdict: go for `hotcraft run`.** An unmodified C or C++ debug build can be
patched while it runs, on macOS arm64 and Linux x86-64, with its state kept.
Two things are still open: attaching to a program that is already running,
and a run on real x86-64 hardware.

| # | Criterion | macOS arm64 (clang) | Linux x86-64 (gcc 12) |
|---|---|---|---|
| 1 | Edited function goes live; same PID, state kept | ✅ | ✅ |
| 2 | Statics, same-named statics, thread-locals, globals | ✅ | ✅ |
| 3 | Virtual calls, function pointers, exceptions | ✅ | ✅ |
| 4 | New functions, globals, templates, libc calls | ✅ | ✅ |
| 5 | Layout and vtable changes refused before patching | ✅ | ✅ |
| 6 | 64 functions swapped at once under 8 threads | ✅ 5,000 swaps | ✅ 1,800–5,000 swaps |
| 7 | Save to live under 1 s | ✅ | ✅ small files; up to 2.2 s, emulated |
| 8 | Same on Linux x86-64 | – | ✅ **under Rosetta emulation only** |
| 9 | Attach to a running program | ⏳ not tried | ⏳ not tried |

Where the time goes: linking takes about 1 ms and the program stands still
for 50–100 µs (about 0.7 ms for 64 functions). The rest is the compiler: about
75 ms for a file without C++ headers, 350–900 ms for one that includes
`<functional>`, `<thread>` and `<vector>`.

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
- **Linux, threads that block all signals:** the patch hung. Now refused, with
  the reason.
- **Linux, late stop signals:** a thread that got its signal after the stop
  was over waited forever. Signals now carry the number of their stop.

A related risk was fixed before it showed up: gcc numbers the statics of C
functions (`n.0`, `n.1`) in an order an edit can change, which could have lost
their values. They are now identified by the function that uses them.

## Known limits

- **Linux: blocked calls return early.** Every patch makes a waiting `poll`,
  `nanosleep` or `epoll_wait` return `EINTR` (5 of 5 patches), because threads
  are stopped with a signal. macOS has no such effect. The fix is to stop
  threads from the hotcraft process with `ptrace`, which also covers threads
  that block signals. It can't be tested under Rosetta.
- **Adding a lambda to a function that has one is refused**, even when it
  would be safe. With clang, so are edits that renumber lambdas elsewhere in
  the file. hotgraft's matching by content is the model for improving this.
- Only the main program is patched, not its shared libraries.
- `-O0` is assumed, not checked: in an optimised build, inlined copies of a
  function would silently keep the old code.
- Two source files with the same name can't be told apart on Linux; hotcraft
  refuses to start.
- After a refused change, you rebuild and restart yourself.
- Patched memory is never freed (16 MiB for code).
- Linux arm64 and Intel Macs aren't supported yet.

## Next

1. Real x86-64: run the suite in CI. For hotgraft, that is where a crash
   showed up that the first tests had missed.
2. Stop threads with `ptrace` on Linux.
3. `hotcraft attach PID`, through lldb on macOS and `ptrace` on Linux.
4. Rebuild and restart automatically after a refused change; warn about `-O1`
   and above.
5. Try it on real open-source projects, then build the SDL or raylib demo.

## Running the tests

```bash
go test ./e2e
```
