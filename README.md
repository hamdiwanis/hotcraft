# hotcraft

Hot reload for C and C++: save a file and the running program picks up the
new code, keeping its memory, threads and open connections. No library to
link, no `update()` call, no splitting your program into a DLL.

**Status: feasibility prototype.** Not ready to use. See
[docs/prototype-plan.md](docs/prototype-plan.md) for what it has to prove and
[docs/spike-results.md](docs/spike-results.md) for what it has proved so far.

```bash
hotcraft run -p build -- ./build/app
```

For a program that uses the whole terminal, `-log FILE` sends hotcraft's
messages to a file.

`-p` is the folder with `compile_commands.json`. The program must be a debug
build (`-O0`), and nothing else about it changes.

Sister project of [hotgraft](https://github.com/hamdiwanis/hotgraft), which
does the same for Go.

Apache-2.0.
