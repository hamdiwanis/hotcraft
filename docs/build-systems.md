<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# Your build system

hcc has to know two things:

- **How to build the program,** from `-build`. It runs that at the start, and
  when a [restart](restart.md) needs a build.
- **How each file is compiled.** That is in `compile_commands.json`. hcc finds it if it
  is in the program's folder. If it is in another one, give that with `-p`. Without
  the file, hcc learns the commands while `-build` runs.

Make a debug build, `-g -O0`. [Optimised ones](patching.md#optimised-builds) work
less well. Each example below is for a program
called `app`.

## CMake with Ninja

```bash
cmake -G Ninja -B build -DCMAKE_BUILD_TYPE=Debug -DCMAKE_EXPORT_COMPILE_COMMANDS=ON
hcc run -build "cmake --build build" -- build/app
```

If CMake puts the program further down, such as in `build/bin`, add `-p build`.

After a change in `CMakeLists.txt` or another file that says how to build, hcc says that it
`counts from the next build on`. Press Ctrl-\ or type `hcc restart`: then it builds. A save
that needs a restart anyway brings the change along too.

## CMake with Make

```bash
cmake -G "Unix Makefiles" -B build -DCMAKE_BUILD_TYPE=Debug -DCMAKE_EXPORT_COMPILE_COMMANDS=ON
hcc run -build "cmake --build build" -- build/app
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
hcc run -build "meson compile -C build" -- build/app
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

If a file changes while the build runs, hcc builds once more: you may have saved it
too late for the compiler. It doesn't do that for a file that says at its start that
nobody should edit it, as those of `moc`, `uic` and `protoc` do, if all that uses it was
compiled later, and without precompiled headers or modules. Let your own generator write
`// DO NOT EDIT` in the first line.

So hcc doesn't notice when you edit such a file by hand and save it while the build
compiles a file that uses it. The program lacks that change until you save the file
again, build, and start the program again.

## Precompiled headers, unity builds and modules

These need no setting:

- **Precompiled headers:** hcc makes its own from the same header, and leaves
  those of your build alone.
- **Unity builds:** hcc compiles only the part of the source that you saved, if the
  edit is inside plain functions. The first save of a source usually still compiles the
  whole unity file. So does a change that other sources in it may depend on: a macro, a
  template, an `inline` function, a variable, a new function or a header. Optimised unity
  files and those with sanitizers are always compiled whole. With `-v`, hcc says what it
  compiled and why. [How it works](spike-results.md#parts-of-unity-files).
- **C++20 modules:** an edit to a module reaches every file that imports it. If a
  file imports another module than before, that needs a restart. Header units
  (`import <vector>;`) don't work.

## Sanitizers

Build with `-fsanitize=address`, `undefined` or `thread` as always. Mistakes in
patched code are found too. What to know:

- On Linux, reports name a patched function, but not the line. Some show the
  name only as that of a file: `(…/scale(int)+0x1023)`.
- With the address sanitizer, most changes to a table of constants need a restart.
- The address sanitizer ends the program after a mistake, as it does without hcc.
  The program doesn't wait for your fix then.

The [known limits](spike-results.md#known-limits) have the rest.
