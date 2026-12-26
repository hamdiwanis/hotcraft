<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# Prototype plan

This is the first plan, from 23 December 2026, kept as it was. Optimised builds, shared
libraries and new layouts, which it leaves out, work by now, with
[limits](limits.md). The [backlog](backlog.md) says how far things are.

Question to answer: can a tool change functions inside a running C/C++
program on macOS and Linux **without any change to that program**, and do it
more reliably than jet-live, the closest existing tool?

jet-live needs its library linked in and an `update()` call in the program,
isn't thread-safe, and crashes when a class layout or vtable changes.

## How it works

1. `hcc run -- ./app` starts the program with a small agent library
   preloaded (`DYLD_INSERT_LIBRARIES` / `LD_PRELOAD`). Nothing is linked in.
2. On save, hotcraft runs that file's command from `compile_commands.json`,
   plus a few flags, to get a new object file.
3. It compares the new object with the previous one, function by function,
   and picks the functions that changed.
4. It links those functions itself, outside the program. Every global,
   static, function and thread-local the program already has resolves to the
   program's own copy, so state is shared. Only what is new gets new memory.
5. The agent writes the result into memory near the program, pauses the
   other threads, and writes a jump at the start of each old function.

All decisions are made in the `hcc` process. The agent only does basic
operations: look up a symbol, write memory, register unwind tables, redirect.

## Go / no-go

| # | Criterion |
|---|---|
| 1 | An unmodified `-O0` program picks up an edited function; same PID, state kept |
| 2 | Same-named statics in two files, function-local statics, globals and thread-locals all keep their values |
| 3 | Virtual calls, function pointers, and exceptions thrown through patched code work |
| 4 | New functions, strings, globals, and libc calls the program never made before work |
| 5 | A changed class layout or vtable is detected before anything is patched |
| 6 | Many threads can call a function while it is patched thousands of times |
| 7 | Save to live in under 1 s |
| 8 | The same on Linux x86-64 |
| 9 | Attach to a program that is already running |

## Out of scope for the prototype

Optimised builds, patching shared libraries other than the main program,
Windows, migrating objects to a new layout.
