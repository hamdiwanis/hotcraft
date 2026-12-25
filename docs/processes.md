<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# Several programs and processes

## Programs that run side by side

A server and its clients can share one hcc. Put each further program with its
arguments behind `-and`:

```bash
hcc run -p build -build "cmake --build build" -and "build/client --port 1" -and "build/client --port 1 --name 'the other'" -- build/server --port 1
```

Or in a [settings file](settings.md):

```json
{
  "program": "build/server",
  "args": ["--port", "1"],
  "and": ["build/client --port 1", "build/client --port 1 --name 'the other'"]
}
```

The first program starts first and has the keyboard. hcc writes the name of a
program in front of what it says about it, such as `client 2`.

A save goes to every program that contains the file, or to none of them. If one
can't take it, the others keep their old code too, so that they still understand
each other. With `-build`, only the one that needs it starts again, and then the
others get the change. A file that several programs use is compiled once.
If another one loads a library meanwhile that has the change already, it waits in
`dlopen` for a few seconds, and starts again if the change isn't in by then.

If a program ends, the others go on. `hcc pause`, `hcc patch` and `hcc resume`
count for all of them. For other commands, name one with `-pid`; `hcc status`
shows the numbers.

Two `hcc run` in two terminals work as well, but each decides for itself. They
don't build at the same time.

## fork

Processes that your program makes with `fork` are patched together with it. hcc
says in how many, and names those that it can't patch, with [the
reason](refusals.md#processes-that-the-program-forked). [Hooks](hooks.md) only run
in the program itself.

A process that goes on with `exec` runs a program of its own. hcc doesn't patch
that, and names it if it is the same executable. To patch it too, start it with
`-and` instead.

## The same program, started by hand

Another instance that you start without hcc only has what was in the last build.
hcc names it if that is older than the patches.
