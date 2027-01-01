<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# Troubleshooting

## Ask the doctor

Put `doctor` in place of `run` and leave the rest:

```bash
hcc doctor -p build -build "cmake --build build" -- build/app
```

It checks the compiler, the compile commands, debug information and optimisation,
and patches a small test program. Each problem comes with what to do about it.
Without a program, it only checks the computer.

## A save has no effect

| What you see | Why |
|---|---|
| `waiting for hcc patch: main.cpp` | Somebody has typed `hcc pause`, or started hcc with [`-manual`](commands.md#several-files-at-once) |
| hcc says nothing | It doesn't watch this file. It says so if the file belongs to another program. A change in `CMakeLists.txt` needs a build; with `-build`, hcc says so. `ignore` in the [settings](settings.md) also leaves files out |
| `no function changed` | The compiled code is the same, for example after a new comment. Or the change is in a macro or template that nothing uses |
| `still running its old code: serve. It gets the new code when it is called again` | The function hasn't returned since, for example because it waits for input |
| `still using the old levels: run. It gets the new data when it is called again` | The call of `run` has a pointer to the constant as it was |
| `not run since the patch: setup. If it only runs at startup, a restart is needed: press Ctrl-\ or type hcc restart` | Nothing has called the function since, for example because it only opens a window. `now it ran: setup` follows when something does |
| `main keeps its old code, because it runs until the program ends and can't go on in the new one (line 12 changed); a restart is needed: press Ctrl-\ or type hcc restart` | The change is outside of its loop, or the loop [can't be moved](refusals.md#code-that-is-running) |
| `a debugger has stopped the program. hcc goes on when the program does` | The save goes in when you let the program run. If it was `a signal`, `kill -CONT` and the number of the program does that |
| `the program is loading a library, or goes through the list of them. hcc goes on when that is done` | A save waits while the constructor of a library that the program loads runs, or a function that it gave to `dl_iterate_phdr`. Ctrl-\ restarts the program without waiting for that |
| `hcc (pid 42) is stopped and doesn't answer; let it go on first, with fg or kill -CONT 42` | You typed a command for that hcc, or for a program that it may have, after Ctrl-Z in its terminal |
| `libplug.so was loaded without the changes that didn't get into the program` | An earlier save was refused or didn't compile. The next good save brings both up to date |
| `libplug.so was loaded without the latest changes, which hcc is compiling` | The library runs its old code if that takes more than 5 seconds. `patched` follows when it has the changes |
| `a library was loaded with changes that the program lacks`, or `without the latest changes`, and needs a restart | The program goes on, but the library [may not fit it](patching.md#shared-libraries). Don't rely on it until it has started again. Without `-build`, build and restart it yourself |
| `part.cpp was changed after libplug.so was built. Its edits are refused` | hcc doesn't know what the library has. Build before you start the program, or use `-build` |
| `kept the current value of speed; the new initial value applies after a restart` | The program may have changed it, so it goes on with the value that it has. See [initial values](patching.md#initial-values) |
| `kept the current value of speed; the new initial value applies after a build and a restart`<br>`the new initial value of speed needs a build` | The variable is in a library, which starts with the values that are in its file. With `-build`, a restart builds it |
| `the program's answer to hcc is damaged, so it can't be patched anymore; restart it` | The program wrote over memory or into a file that isn't its own, and hit hotcraft's agent. Look for that mistake: it can hit your own data too. With `-build`, hcc restarts the program |
| `coroutines that began before go on in their old code until they end: load()` | Only a [coroutine](patching.md#coroutines) that begins after the save has the new code. One that never ends needs a restart |
| `main.cpp has no code for on_key() any more, but it may still run as it was` | You removed or renamed the function, or nothing in the file uses it now. But another file calls it, a pointer to it is in the program's memory, such as a callback, or a thread is in it. What still runs it gets no edits and no new constants. Register the new function, or restart. hcc says it once, and can't tell a pointer that is never used again |
| `patched`, but it looks the same | The function runs, but maybe not up to the changed line. Or another one draws what you see: `hcc ran` shows [what runs](commands.md#hcc-ran) |
| `not patched` | The message says why, and [here](refusals.md) is what to do |

## hcc doesn't start the program

`hcc doctor` explains most of these. Others:

| Message | What to do |
|---|---|
| `main.c was changed after app was built; build it again first` | Give hcc the build command with `-build`, or build first |
| `the build command ended well but didn't bring app up to date: main.c is newer. Make a clean build` | Do that once. Some builds don't link again if only a comment changed; add `&& touch app` to the command |
| `hcc doesn't know how app is compiled, because the build had no reason to do it now.` | Make a clean build once. See [Makefile](build-systems.md#makefile) |
| `build/compile_commands.json belongs to ann, so hcc doesn't run the commands in it. If you trust ann, name the folder with -p build` | hcc would run ann's commands as you. If that is fine, do it. [Whose files hcc trusts](../SECURITY.md#whose-files-it-trusts) |
| `every user can write to build, so hcc doesn't run the commands in it. Change that with chmod o-w, or, if you trust all of them, name the folder with -p build` | One of the two: `chmod o-w build` |
| `hotcraft.json belongs to ann, so hcc doesn't use it. If you trust ann, start hcc in the folder of the file` | hcc goes on without its settings. In that folder it uses them |
| `the program ended at once` | Does it run without hcc, from the same folder? |
| `run.sh is a script. Name the program that it starts with -exe` | [Do that](commands.md#a-script-that-starts-the-program) |
| `./run.sh hasn't started build/app yet, or it did so without LD_PRELOAD and HOTCRAFT_SOCKET, which hcc has set for it` | The script has to pass on the environment. `sudo` and `env -i` don't. If it preloads a library itself, it has to keep hcc's: `LD_PRELOAD="$LD_PRELOAD:libjemalloc.so"` |
| `macOS doesn't let /bin/sh pass hotcraft on to what it starts. Use a shell from another place, such as Homebrew's, or start the program itself` | Do that |
| `hcc's cache ~/.cache/hotcraft belongs to root, and hcc loads libraries from there. Delete it, and hcc makes a new one`<br>`others can change hcc's cache ~/.cache/hotcraft, and hcc loads libraries from there. Delete it, and hcc makes a new one` | `sudo rm -r ~/.cache/hotcraft`, or on a Mac `sudo rm -r ~/Library/Caches/hotcraft`. On Linux, you can also name another folder in `XDG_CACHE_HOME` |
| `app is statically linked, so it can't load hotcraft's agent. Link it without -static` | Do that |
| `the program didn't load hotcraft's agent (is it signed with the hardened runtime?)` | On a Mac, sign your debug build without it |

## It is slow

`-v` shows where the time goes. Mostly it is the compiler: a file with large C++
headers takes a second or more. hcc makes precompiled headers for the files that you
save, so the second save of a file is faster than the first. After the start, hcc
compiles every file of the program once in the background. A save that comes earlier
waits for that, unless it only changes function bodies in one source file.
[More about that](spike-results.md#fast-start).

If a compiler hangs, hcc stops it after 10 minutes and says
`main.cpp: the compiler wasn't done after 10 minutes, so hcc stopped it`.
`compile_limit` in the [settings](settings.md) is another time. A newer save of the
file doesn't wait for that: it starts the compile again. So do `hcc restart` and
Ctrl-\.

`app.h changes during every build` means that the build itself writes the file. hcc
builds twice then, since it can't tell that from your save. If the file is generated, a
[line at its start](build-systems.md#generated-code) helps. If not, have the build
write it only when something in it is different. That is the only way for a header that
the build writes after it has linked the program: hcc doesn't start then. If you saved
the file yourself in both builds, just start hcc again.

`the build didn't notice that app.h changed, so hcc has it make that again` comes from a
build that doesn't know who uses the header, such as a simple Makefile. hcc gives those
object files an old date and builds once more.
`util.h was changed after util.c was compiled, and the build didn't notice. Building
again didn't help` is for a header that hcc only found while the program ran already.
The program has the old one then, and hcc can't patch `util.c`.
`the build command ended well but didn't bring app up to date` means that this didn't
help either. Make a clean build then.

## When hcc can't attach

| Message | What to do |
|---|---|
| `this system lets only root look into a program that is already running (kernel.yama.ptrace_scope): use sudo hcc attach, or start the program with hcc run` | One of the two |
| `this system lets nobody look into a running program (kernel.yama.ptrace_scope is 3)` | Start the program with `hcc run` |
| `the system doesn't let hcc look into pid 42 (ptrace); a container needs the capability SYS_PTRACE for that` | See [containers](containers.md#ptrace) |
| `pid 42 belongs to root: run hcc as that user or with sudo` | Do that |
| `app/compile_commands.json belongs to ann, so hcc doesn't run the commands in it. If you trust ann, name the folder with -p app. If the program is theirs too, you can also run hcc as ann` | As root, hcc would run ann's commands as root. Better run hcc as ann, or let ann start `sudo hcc attach`. In a container with your own project, use `-p`. [Whose files hcc trusts](../SECURITY.md#whose-files-it-trusts) |
| `another program looks into this one: gdb, pid 43. End that first` | Often a debugger |
| `the program is stopped; let it go on first, with fg or kill -CONT 42` | Do that |
| `there is no program with pid 42` | It has ended, or the number is wrong |
| `the program has ended` | Start it again |
| `pid 42 isn't a program that can be edited: it isn't a 64-bit program, or it hasn't begun yet` | A process of the system, or a 32-bit program |
| `app isn't the file that the program was started from any more, most likely because it was built again. Start the program again` | Do that |
| `the program keeps starting others in its place; try again` | It calls `exec` again and again, such as a script that starts one. Try again once it has become the program you want |
| `its code isn't the same as in its file any more: hcc has edited it before, or a debugger has set breakpoints. Start it again` | Do that |
| `hcc is already editing this program (pid 4711)`<br>`hcc is already editing this program` | End the other hcc first |
| `an hcc that has ended (pid 4711) patched it at 14:05: draw(). Only that one knew what the program runs now, so start the program again` | Do that |
| `the program is statically linked, so it can't load hotcraft's agent. Link it without -static` | Do that |
| `the program is built for another kind of CPU than hcc` | hcc and the program must be for the same |
| `the program uses musl; hotcraft's agent needs glibc` | Start the program with `hcc run`, which works with musl |
| `the program restricts its own system calls (seccomp) and could be killed for loading the agent` | Turn that off in the debug build |
| `the program runs with a shadow stack (CET), which could end it for loading the agent. Start it with hcc run`<br>On ARM it says `GCS` | Do that |
| `the memory near the program is full: 61 times, hcc attach has left something there that may still be in use. Start the program again` | Do that. These were times with a patched library or `hcc ran` |
| `the program runs in a PID namespace of its own, most likely a container. Run hcc in there`<br>`the program sees other files than hcc (it has a mount namespace of its own), most likely in a container. Run hcc in there` | See [containers](containers.md#attach) |
| `the program doesn't load the agent: it may still be loading another library`<br>`the program is loading a library` | Try again |
| `it takes too long to follow the program's calls: its unwind tables are damaged or very large` | The program stood still for 2 seconds while hcc looked for a safe moment, and goes on. Start it with `hcc run` |
| `the program's C library can't load another library: hcc needs glibc 2.34 or newer, or a program that is linked with -pthread and -ldl` | Do one of the two, or start the program with `hcc run` |
| `the program's C library isn't known, or its file was replaced since the program started. Start the program again` | Do that. An update of the system can replace the file. A C library other than glibc needs `hcc run` |
| `found no moment when the program could safely load the agent (thread 43: it is in malloc)` | Try again, best while the program waits for something. The end says what the first thread did: `it is in malloc`, `it was called by the C library`, or `the program has its own malloc, and the thread may be in it`. If it stays like that, start the program with `hcc run` |
| `the program's threads can't be stopped: operation not permitted` | See [containers](containers.md#ptrace) |
| `the program can't open the agent: too many open files`<br>`the program can't open a socket: too many open files`<br>`the program can't start another thread: resource temporarily unavailable` | The program has reached a limit of the system, here for open files (`ulimit -n`) or threads (`ulimit -u`), or forbids itself the call. Raise the limit, or start the program with `hcc run` |
| `hcc can't take the program's socket (this needs Linux 5.6): operation not permitted` | Start the program with `hcc run` |
| `the program has no room for a few more instructions`<br>`the program can't be found in its own memory` | Start the program with `hcc run` |
| `hcc attach needs Linux 5.6 or newer` | Start the program with `hcc run` |
| `the program's main thread has ended, and hcc attach needs Linux 6.9 for such a program: invalid argument` | Start the program with `hcc run` |

## Report a problem

```bash
hcc report -p build -build "cmake --build build" -- build/app
```

This writes `hcc-report.txt`: versions, what the doctor found, the commands, and
hcc's messages from the last run. It sends nothing. Read it before you pass it on,
since it can quote your code and has your compile options, then add it to an
[issue](https://github.com/hamdiwanis/hotcraft/issues). For a security problem, see
[SECURITY.md](../SECURITY.md).
