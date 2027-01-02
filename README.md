<p align="center">
  <img src="docs/logo.svg" alt="hotcraft" width="440">
</p>

Hot reload for C and C++: save a file and the running program picks up the
new code, keeping its memory, threads and open connections. No library to
link, no `update()` call, no splitting your program into a DLL.

![Three saves change a running platformer: higher jumps, an evening sky, and a hat for the hero](docs/demo.gif)

**Status: early.** It works best with debug builds. Expect mistakes, and read [what
doesn't work](docs/limits.md).

```bash
hcc run -build "cmake --build build" -- build/app
```

`hcc` is hotcraft's command. It starts your program, and patches it each time you
save. If a change can't be patched safely, such as a new field in a struct, hcc says
why, and starts the program again with the change. After a crash, the program waits
for your fix and goes on.

Use a debug build (`-g -O0`) if you can. Nothing else about your program changes.

It works on Linux, on x86-64 and ARM, and on a Mac with Apple silicon. The automatic tests
run on all three. A few things work less well [on ARM](docs/limits.md#linux-on-arm) and
[on a Mac](docs/limits.md#on-a-mac).

## Read on

- [Getting started](docs/start.md), in five minutes
- [Your build system](docs/build-systems.md): CMake, Make, Meson, Bazel, your own script
- [What can be patched](docs/patching.md), and [what to do](docs/refusals.md) when hcc refuses
- [Limits](docs/limits.md): what can crash, and what hcc doesn't notice
- [Restart, crash and debugger](docs/restart.md)
- [Several programs](docs/processes.md), such as a server and its clients, and `fork`
- [An extension for VS Code](editors/vscode), and `hcc mcp` for
  [coding agents](docs/protocol.md#for-coding-agents)
- [Recipes](docs/recipes.md) for SDL3, raylib, Dear ImGui, Qt 6 and GTK 4
- [Troubleshooting](docs/troubleshooting.md), which starts with `hcc doctor`
- [How it works](docs/how-it-works.md), and how it [compares](docs/compared.md) with
  Live++ and others
- [The whole manual](docs/README.md), also as a
  [website](https://hamdiwanis.github.io/hotcraft/)

## Install

<!-- #region install -->

Homebrew:

```bash
brew install hamdiwanis/tap/hotcraft
```

A download for Linux x86-64. For a Mac with Apple silicon, take `darwin-arm64`, and for
Linux on ARM `linux-arm64`:

```bash
curl -fsSL https://github.com/hamdiwanis/hotcraft/releases/latest/download/hcc-linux-amd64.tar.gz | tar -xzf - hcc
sudo mkdir -p /usr/local/bin && sudo install hcc /usr/local/bin/
```

With Go 1.25 or newer: `go install github.com/hamdiwanis/hotcraft/cmd/hcc@latest`.

Or build it from source, also with Go:

```bash
git clone https://github.com/hamdiwanis/hotcraft && cd hotcraft
go build -o bin/hcc ./cmd/hcc
```

hotcraft needs a C compiler too. At the first start it builds the small library
that it loads into your program.

## Something to try it on

```bash
hcc try doom
```

This fetches [Chocolate Doom](https://github.com/chocolate-doom/chocolate-doom)
and the free levels of [Freedoom](https://freedoom.github.io) into a folder
called `doom`, builds them, starts the game and names a few lines to change. It
needs git, CMake, SDL2 and SDL2_mixer, and says how to install them if they're
missing. To start over, delete the folder.

The game in the recording is [examples/game](examples/game). It has a list of
edits to try too.

## What it leaves on your computer

hotcraft sends nothing anywhere. It opens no network connection, looks for no
updates and counts nothing. The one exception is `hcc try`, which fetches the
program that you ask for.

To uninstall it, end the programs that run under it, then delete:

- the command: `brew uninstall hotcraft`, or `rm "$(command -v hcc)"`
- `~/.cache/hotcraft`, on a Mac `~/Library/Caches/hotcraft`. It has the small
  libraries that hotcraft built, compiled files for a faster start (at most
  [2 GB](docs/settings.md)), the compile commands that it learned from your builds, the
  programs of `hcc test`, and its messages from the last run of each program. If you set
  `XDG_CACHE_HOME`, it is in there on Linux
- the folders called `hotcraft-` and a number in `$TMPDIR` or `/tmp`, and on Linux
  `/tmp/perf-PID.map`, with the process number of your program. There are none,
  unless hcc was killed. The next hcc deletes those too

In your projects, there is only what you put there: `hotcraft.json`,
`hcc-report.txt`, or the folder of `hcc try`.

<!-- #endregion install -->

## More

[Changelog](CHANGELOG.md) · [Report a security problem](SECURITY.md) ·
[What is planned](docs/backlog.md)

Sister project of [hotgraft](https://github.com/hamdiwanis/hotgraft), which
does the same for Go.

Apache-2.0.
