# Six real programs

Can hotcraft be trusted with a program that nobody wrote for it? This test
takes six well-known ones, starts each under `hcc` and saves 20 edits, one
after the other, into the same running process.

```bash
go run ./tools/realworld
```

fetches the programs at a fixed version into your cache folder, builds them
with `-g -O0`, runs the edits and prints a table. `-h` lists the options and
the packages it needs. The edits are in `tools/realworld`, one file for each
program.

## How an edit counts

The edits are ordinary ones: messages, conditions, `switch` cases, constant
tables, macros, functions in headers, new functions and statics. Three or four
in each program are known not to work: a new struct field, code that only runs
at the start, another initial value, a loop that never ends. All were chosen
before hotcraft ran them.

What `hcc` says doesn't decide. The test asks the program: a Redis client, an
SQL query, a tmux command, a line that Doom writes for each tic. It asks before
the save too, so that the answer has to change. After each edit the process
must be the same, and still have what it was given at the start: a key, a table in
memory, a session, a game that goes on.

The first edit comes when `hcc` has compiled every file once, which it does while
the program runs. With `-now` it comes at once. A save that only changes function
bodies then waits for its own file, and any other for all that is left.

- **Live**: the program does what the edit says.
- **Refused**: `hcc` said why it can't be patched, and the program went on as
  before.
- **No effect**: nothing changed, and `hcc` said so: no function is different, or
  none of the patched ones has run since.
- **Wrong**: `hcc` said "patched" and nothing more, but nothing changed. Or the
  program was damaged. There must be none.

## Results on Linux

Measured on 30 December 2026 with gcc 13 on x86-64, with 4 cores and 16 GB of
memory.

| Program | Function edits live | Refused | No effect | Wrong | Typical save | Slowest save | Every file compiled after | Memory of `hcc` |
|---|---|---|---|---|---|---|---|---|
| Chocolate Doom 3.1.1 | 18 of 18 | 2 | 0 | 0 | 0.16 s | 3.9 s | 9.4 s | 93 MB |
| SQLite 3.55.0 | 17 of 17 | 3 | 0 | 0 | 0.29 s | 6.1 s | 6.9 s | 181 MB |
| Redis 8.12.2 | 18 of 18 | 2 | 0 | 0 | 0.72 s | 10.4 s | 39.8 s | 363 MB |
| tmux 3.8a | 17 of 18 | 3 | 0 | 0 | 0.23 s | 9.0 s | 9.0 s | 201 MB |
| Dear ImGui 1.93.1 | 16 of 17 | 3 | 1 | 0 | 2.0 s | 5.3 s | 4.6 s | 311 MB |
| OpenTTD 16.0 | 17 of 18 | 1 | 2 | 0 | 9.9 s | 134.5 s | 13.4 min | 6.1 GB |

That is 103 of 106 function edits, or 97%, and never a wrong "patched". The
slowest saves are those of a header that many files include.

The three that didn't go live:

- **tmux, another alias for a command**: refused. Another table holds the address
  of the one that changed.
- **Dear ImGui, the main loop**: refused. The loop is in `main` and doesn't come
  back to the line that changed.
- **OpenTTD, what the log says about a setting**: patched, but the function
  didn't run again, and `hcc` said so.

With `-now` the same edits go live, and none is wrong. Only the first save that
needs all files takes longer: 13 s for Doom, 47 s for Redis, almost 13 minutes for
OpenTTD.

OpenTTD has 485 large C++ files. That is why its first compile takes so long, and
why `hcc` needs so much memory there. With `-now` it was 6.2 GB.

## Results on a Mac

Measured on 31 December 2026 with Apple's clang 21 on macOS 27.2.1, on an Apple M3
Pro with 12 cores and 36 GB of memory.

| Program | Function edits live | Refused | No effect | Wrong | Typical save | Slowest save | Every file compiled after | Memory of `hcc` |
|---|---|---|---|---|---|---|---|---|
| Chocolate Doom 3.1.1 | 18 of 18 | 2 | 0 | 0 | 0.19 s | 1.1 s | 1.5 s | 134 MB |
| SQLite 3.55.0 | 17 of 17 | 3 | 0 | 0 | 0.28 s | 2.1 s | 3.1 s | 211 MB |
| Redis 8.12.2 | 18 of 18 | 2 | 0 | 0 | 0.41 s | 4.4 s | 5.2 s | 395 MB |
| tmux 3.8a | 17 of 18 | 3 | 0 | 0 | 0.27 s | 4.9 s | 4.3 s | 307 MB |
| Dear ImGui 1.93.1 | 16 of 17 | 3 | 1 | 0 | 1.1 s | 3.0 s | 1.1 s | 357 MB |
| OpenTTD 16.0 | 16 of 18 | 2 | 2 | 0 | 3.7 s | 23.1 s | 110 s | 2.8 GB |

That is 102 of 106 function edits, or 96%, and never a wrong "patched". The three
that don't go live on Linux don't here either. One more is refused:

- **OpenTTD, the main loop**: it goes on with its old code until it is called again,
  and `hcc` says so. hcc can't move the variables of a running call on arm64.

With `-now` the counts are the same. The first save of OpenTTD that needs all files
takes about two minutes then.
