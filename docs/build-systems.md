<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# Your build system

hcc has to know two things:

- **How to build the program,** from `-build`. It runs that at the start, and
  when a [restart](restart.md) needs a build.
- **How each file is compiled.** That is in `compile_commands.json`, whose folder
  you give with `-p`. Without that file, hcc learns it while `-build` runs.

Make a debug build, `-g -O0`. [Optimised ones](patching.md#optimised-builds) work
less well. Each example below is for a program
called `app`.

## CMake with Ninja

```bash
cmake -G Ninja -B build -DCMAKE_BUILD_TYPE=Debug -DCMAKE_EXPORT_COMPILE_COMMANDS=ON
hcc run -p build -build "cmake --build build" -- build/app
```

After a change in `CMakeLists.txt`, save a source file too: hcc only watches
sources, headers and `compile_commands.json`.

## CMake with Make

```bash
cmake -G "Unix Makefiles" -B build -DCMAKE_BUILD_TYPE=Debug -DCMAKE_EXPORT_COMPILE_COMMANDS=ON
hcc run -p build -build "cmake --build build" -- build/app
```

## Makefile

```bash
make clean
hcc run -build make -- ./app
```

hcc learns the commands while `make` runs. A build only runs what is out of
date, so start from a clean one the first time. hcc remembers the commands after
that, and names the files that it doesn't know.

This doesn't see a compiler that is linked statically, on Linux, or one that a
Mac's build calls by its full path. Then make a `compile_commands.json` with a
tool such as [Bear](https://github.com/rizsotto/Bear) and give its folder with
`-p`.

If the Makefile sets no debug options, give them to it, for example with
`-build "make CFLAGS='-g -O0'"`.

## Meson

```bash
meson setup build
hcc run -p build -build "meson compile -C build" -- build/app
```

Meson makes debug builds unless you ask for something else, and always writes
`compile_commands.json`.

## Your own script

```bash
hcc run -build ./build.sh -- ./app
```

This works as with a Makefile: hcc learns the commands while the script runs.
A script that compiles everything each time is fine, but a restart that needs a
build then takes as long as all of it.

## Bazel

Bazel compiles in a process of its own, so hcc can't learn the commands from it.
Ask Bazel for them. This needs `jq`:

```bash
bazel build -c dbg //:app
bazel aquery -c dbg --output=jsonproto 'mnemonic("CppCompile", deps(//:app))' |
	jq --arg dir "$(bazel info execution_root)" \
		'[.actions[].arguments | {directory: $dir, file: .[index("-c") + 1], arguments: .}]' > compile_commands.json
hcc run -p . -build "bazel build -c dbg //:app && touch bazel-bin/app" -- bazel-bin/app
```

Do the `aquery` step again when you add a source file or change an option.

The `touch` is there because Bazel looks at what is in a file, not at its date.
After a change in a comment it doesn't link again. hcc would then take the
program for older than its sources.

This was tried with Bazel 9 on Linux, on a small project with one library.

## Generated code

If your build makes sources from other files, such as `.proto` files or Qt's
headers, tell hcc how with [`generate`](settings.md). It then runs that before
it compiles.

## Other set-ups

Precompiled headers, unity builds, C++20 modules and the address, undefined
behaviour and thread sanitizers work as in your own build. What doesn't is in
[the known limits](spike-results.md#known-limits).
