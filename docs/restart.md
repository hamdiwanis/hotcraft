<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# Restart, crash and debugger

## Restart

With `-build`, hcc starts the program again by itself when a change can't be
[patched](refusals.md). The new one has everything that you saved. What the old one
had in memory is gone.

Mostly this needs no build: hcc starts the program that you built last, and puts
the changes in before its code runs. [Some changes](refusals.md#a-restart-that-needs-a-build)
need a build. The old program goes on until that is done, and stays if it fails.

**The file on the disk stays as you built it.** So build before you run the
program without hcc.

You can also ask for a restart: press Ctrl-\ in hcc's terminal, or type
`hcc restart` in another one. This works without `-build` too, unless only a build
can bring in your changes. If your program takes over the keyboard, only
`hcc restart` works. Both stop a compile or `generate` command that is under way,
as it may hang, and start it again if the restart needs it.

hcc ends the program with the signal `SIGTERM`, and kills it if it is still there
after a few seconds. Processes that your program has started are left alone. If
one of them holds a port, the new program can't have it.

hcc never restarts a program that it didn't start itself, see
[`hcc attach`](commands.md#hcc-attach).

## Crash

When the program crashes, it waits, and hcc says where it was. Save the fix, and
the program goes on with everything it had in memory: the function that you
corrected runs again, with the same arguments. An exception that nobody catches
and a failed `assert` count as a crash. If several threads crash, all of them wait,
and go on together.

In another terminal, there are two more ways to go on:

- `hcc retry` runs the function again without a change, for example after you have
  put a missing file in its place.
- `hcc skip` leaves the function. Its caller gets 0.

What the function did before it crashed happens twice, such as counting something.
An exception that it threw or caught is over.

Going on isn't always safe, because nothing cleans up after the calls that are given up.
Then hcc says `It can't go on`, and why, and the program ends. With `-build`, your
next save starts it again.

| Why it can't go on | Message |
|---|---|
| It wasn't in your code, or memory is damaged | `it wasn't in a function of the program, or its stack is damaged`<br>`its stack is damaged`<br>`free crashed, so the heap is damaged` |
| A lock would stay taken | `load() may hold a lock (it calls pthread_mutex_unlock)`<br>`it was in fopen, which may hold a lock`<br>`it was called by dlopen, which holds a lock that hcc needs too` |
| An object would never be destroyed, or stay half done | `load() has an object that must be destroyed (it calls File::~File())`<br>`load() was just creating a static variable`<br>`load() may have been creating a static variable`<br>`File::File() would leave an object half done` |
| Something that can't run again | `main and what runs before it can't start over`<br>`it was in a signal handler`<br>`its arguments may have changed since it was called`<br>`load() is a coroutine that goes on in its old code`<br>`load() has other parameters now`<br>`the caller of load() needs its result` |
| hcc doesn't know enough | `load() is optimised, so hcc can't tell what it would leave behind`<br>`load() was replaced while it ran`<br>`hcc doesn't know the source of load()`<br>`the code of load() is unusual`<br>`nobody knows what called load()`<br>`hcc can't tell which exceptions load() was handling`<br>`too many different functions are on the stack`<br>`libraries are in the middle of the calls`<br>`no function on its stack can run again`<br>`no function on its stack can be left` |

hcc finds a lock by the calls to functions with `unlock` in their name. It can't see
one that your program has made itself, such as a loop around an atomic variable. If a
function may crash while it holds one, start the program again.

A program that handles crashes itself, as those with a crash reporter or
AddressSanitizer do, goes on doing that. One that `hcc attach` edits waits too, until
you end hcc: then it ends, as it would without hcc.

## Debugger

Start the program with hcc first, then attach gdb or lldb to the process number that
hcc shows:

```bash
gdb -p PID
lldb -p PID
```

Breakpoints, stepping, variables and backtraces work in patched code, and you can
save while the debugger is attached. A breakpoint moves into the new code with the
patch. While the debugger has the program stopped, a save waits until it goes on.

What to know:

- `step` from a caller into a patched function goes past it. Set a breakpoint in the
  function instead.
- With gcc and a `=` in the path of your project, the debugger's list of files also has
  one from hcc's temporary folder. Breakpoints work.
- If gcc built the program, gdb stops twice at a function that is patched. The
  parameters have their values the second time.
- hcc doesn't patch a function that has a breakpoint right where its jump must go. It
  says so, and changes nothing.
- hcc says `don't set a breakpoint on old lines of draw() (draw.cpp:12): the program
  could crash` in [rare cases](spike-results.md#debuggers). A breakpoint at that line or
  at `draw` itself gets a place in the old code too, where hcc's jump is. If you need
  it, switch the old place off before the program goes on: `disable 1.1` in gdb or
  `breakpoint disable 1.1` in lldb switches off the first one of breakpoint 1.
- On Ubuntu, only root may attach to a program that is running already, unless
  you allow it with `sudo sysctl kernel.yama.ptrace_scope=0`.
- On macOS, tell lldb first to look for patched code:
  `settings set plugin.jit-loader.gdb.enable on`. For a crash to reach hcc and not
  stop lldb, also type
  `settings set platform.plugin.darwin.ignored-exceptions EXC_BAD_ACCESS`.

VS Code attaches with the same gdb. This is for `launch.json`, and hasn't been tried
yet:

```json
{ "name": "attach", "type": "cppdbg", "request": "attach", "MIMode": "gdb",
  "program": "${workspaceFolder}/build/app", "processId": "${command:pickProcess}" }
```

The rest of the limits is in the [measurements](spike-results.md#debuggers).

### Optimised code in a debugger

A debugger shows little of optimised code. Two commands change that for one file of the
running program:

```bash
hcc deoptimize src/part.cpp
hcc optimize src/part.cpp
```

The first gives the file's functions unoptimised code, and the second puts them
back, with your edits. Use both while no debugger is attached. Copies of its
functions inside other files stay optimised. The file is compiled as with
`-O0`, so code under `#ifdef __OPTIMIZE__` isn't in it.
