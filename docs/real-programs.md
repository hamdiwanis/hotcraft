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
