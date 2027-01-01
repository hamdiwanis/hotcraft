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

If such a process loads a shared library itself, that has the code of its last
build. If that is older than your changes, hcc says so before the library's functions
run. If the program was patched with another version of a header that the library
uses, the two don't fit together, and with `-build` hcc builds and starts the program
again.

A process that goes on with `exec` runs a program of its own. If that is the same
executable, hcc patches it too with [`-children`](#a-program-that-starts-itself-again),
and otherwise names it. Another program needs [`-and`](#programs-that-run-side-by-side),
so hcc has to start it.

## A program that starts itself again

A server may start its workers as further processes of the same executable, or go on
as a new process of itself with `exec`, to take over new settings. With `-children`,
hcc edits those too:

```bash
hcc run -p build -children -- build/server --port 1
```

Or `"children": true` in a [settings file](settings.md). They are called `server 2`,
`server 3` and so on, and the rest is as for [a script that starts the program several
times](#a-script-that-starts-the-program-several-times): hcc edits those that run for more
than a second, they get the earlier patches first, a save goes to all of them or to none,
and a restart ends all of them and needs a build.

hcc's library is then also loaded into everything else that your program starts, such as
a shell or a compiler. There it does nothing, except on [a Mac without system integrity
protection](limits.md#on-a-mac). A process that the program starts with
other environment variables than its own doesn't have it, and isn't edited.

## A script that starts the program several times

With [`-exe`](commands.md#a-script-that-starts-the-program), hcc edits each instance
that the script starts and that runs for more than a second. They are called `app 2`,
`app 3` and so on, and get the earlier patches first. A save goes to all of them or to
none. A restart is one of the script, with everything that it starts. Without `-build`,
that starts the program as you last built it, so build it first if hcc asks for that.

There can be nine at the same time. hcc names those that come after that, and
doesn't edit them. With a [generate command](settings.md), hcc has to know what that
reads (`generate_from`), or it only edits the first one.

## The same program, started in another way

An instance that you start without hcc, or that the program starts itself, only has
what was in the last build. hcc names it if that is older than the patches.

hcc only patches those that the program starts with
[`-children`](#a-program-that-starts-itself-again). Without that, it takes its own
variables out of the program's environment. Otherwise its library would be loaded into
everything that your program runs, such as a shell or a compiler.
