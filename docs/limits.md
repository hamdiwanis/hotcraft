<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# Limits

If hcc knows that a patch isn't safe, it [refuses](refusals.md). This page is about what
it can't know, and what it can't do. The
[measurements](spike-results.md#known-limits) have the details and the rare cases.

## What can crash

- **Memory with an old size.** After `#define SLOTS 4` becomes `8`, new code counts to
  8, but memory from `malloc(SLOTS)` is as small as before. Restart after such a change.
  It is the same with memory for the rows of a constant table that got more of them.
- **Memory that gets another type.** If `new Cat` becomes `new Dog`, and only a
  `void*` or a pointer to a base class leads to the object, new code reads the old
  `Cat` as a `Dog`. hcc notices that if it is a name such as `using Pet = Cat` that
  changed, mostly. The same goes for a struct that code only uses in `offsetof` or
  `sizeof`.
- **Writing to a string literal.** In patched code that works. The same code crashes
  once you build it and start it again.
- **Objects that your [hooks](hooks.md) forgot,** if they carry a changed struct over.
- **A library with another layout.** If the program loads one while hcc says that a
  restart is needed, it [runs with it](patching.md#shared-libraries) until then.
- **Small stacks without ptrace.** Where [ptrace is forbidden](containers.md#ptrace),
  or a debugger is attached, hcc stops threads with a signal. A fiber with a small
  stack, or a thread whose signal stack was freed, can crash then.

## What hcc doesn't notice

- **Code that ran once.** A change in it is patched, but it doesn't run again.
- **Two of the same name.** If a file gets its own new variable and the other file keeps
  the one that it used, the new one starts at its initial value. hcc says so.
- **Another name.** A variable that you rename starts at its initial value, and so do
  the static variables of a function that you rename, or of a template for another
  type. That is also so if a variable leaves one file, and another file gets it with
  a later save, and nothing in the program used it in between.
- **Names with a number that a macro makes.** A variable or `static` function with
  `__LINE__` or `__COUNTER__` in its name keeps its value when lines move: hcc finds it
  by the text of its statement. That doesn't work for classes, and not if hcc can't read
  the source. If you replace a statement by another one in the same place, that goes on
  with the value, as if you had edited it: a new `LOG_ONCE` there may count as done.
- **Equal rows.** If the rows of a C table only have the same unnamed array, as in
  `{ (int[1]){0}, (int[1]){0} }`, a new one at the start looks like one at the end.
- **Pointers in another form.** A changed constant gets a new place. An offset or a
  compressed pointer still leads to the old one.
- **Some wrong options.** If `compile_commands.json` has another `-D` than your build,
  hcc only sees that if the file's code differs because of it.
- **A change in `CMakeLists.txt` or a `Makefile`,** if you run hcc without `-build`, or if the
  file isn't next to your sources or in a folder above them. With `-build`, hcc says that the
  change needs a restart.
- **Some files with compiler options.** hcc reads `@FILE`, `--config=./FILE` and
  `-specs=FILE` again when they change. It doesn't see that for a `--config` without a
  folder in it. If hcc learned the commands from the build, it also misses a change
  while the build runs, and one from before it started.
- **A header that you delete during the first build,** before the program starts, or
  a file with options or `compile_commands.json` that changes then.
- **A header that you delete after `make clean`,** if no other one takes its place. hcc
  waits for the next build, which may bring it back.
- **A build of your own that misses a deleted header.** A simple Makefile keeps the old
  object files then. With `-build`, hcc has the build make them again.
- **Libraries loaded with `dlmopen`.** hcc says that their code isn't in the program.
- **Other programs that yours starts.** Start those with [`-and`](processes.md).

## What a patch changes for a moment

On Linux, a long `write`, `send` or `recv` can end early and return how much it did, as
after Ctrl-Z. `epoll_wait` and sockets with a timeout wait their full time again.

## Linux on ARM

- **With clang, after you edit a loop that is running,** more changes need a restart than on
  x86-64: hcc can't move the variables of a running call.
- **With clang and `-O3`,** a new static variable in a file that has others needs a build, or a
  restart. `hcc deoptimize` refuses a file with several static variables, unless it is compiled
  with `-mno-global-merge`.
- **A breakpoint at the start of a very small function** is where hcc's jump must go.
  Then hcc doesn't patch that function, and says so.
- **A large program leaves less room for new code:** a jump only reaches 128 MiB. Each
  `hcc attach` that patched a library or counted calls with `hcc ran` also leaves something
  there. After about 6 such times, the program needs a restart.

## On a Mac

- **After you edit a loop that is running,** more changes need a restart than on Linux
  x86-64: hcc can't move the variables of a running call.
- **These need a build, or a restart:** the first thread-local variable of a program,
  and with `-O3` a new static variable in a file that has others.
- **A new initial value can need a restart** where it goes live on Linux. One case is a table
  whose address a function keeps while it calls `printf` with many arguments. hcc then says
  `kept the current value of`.
- **`hcc deoptimize` and `-O3`:** a file with several static variables is refused,
  unless it is compiled with `-mno-global-merge`.
- **A breakpoint at the start of a very small function** is where hcc's jump must go.
  Then hcc doesn't patch that function, and says so. The compiler's option
  `-mno-omit-leaf-frame-pointer` avoids it.
- **`hcc attach` can lose a signal** that the program gets while lldb attaches or
  leaves, and end one waiting call early. The program's parent, if it waits for the
  program's end, can hear at that moment that it has no such child. lldb does the
  same without hcc. On an overloaded Mac, lldb itself can hang. hcc then gives up after
  three minutes. After a patch, each later `hcc attach` has less room for new code.
- **With `-build`, a restart that wasn't needed:** in one test on a slow Mac, hcc took a
  call that waited for input for a loop, and restarted the program. The cause isn't known.
- **If your build changes a header every time,** hcc compiles again after each build to check
  what the program was made from. A save during that check can cost one more build or restart.
- **`-children` without system integrity protection:** macOS then loads hcc's library into
  its own programs too, such as `sh`, and they end at once, as it isn't built for them. hcc
  says so at the start. On a Mac with the normal settings they run.
- **With `-build`, a rebuild can start up to a second later:** the `make` of macOS
  only compares whole seconds.
- **`sample`, Instruments and sanitizers** don't name patched functions.
- **A file without code or data of its own** (an empty one, say) leaves no trace in a
  program on a Mac, so hcc can't tell whether the program has it, and says so when you save
  it. New functions go live once something calls them. What the file does at startup needs a
  build and a restart. hcc doesn't notice a change in a header that only such a file
  includes, or a change from before hcc started. If the object file is gone too, hcc says
  that the file isn't part of the program.
- **With `-dead_strip`,** hcc takes a file of which the linker kept nothing for one that
  isn't in the program, until something calls its code.

## What never works

- Patching a build with `-flto`, a source in assembly or Objective-C, or code that uses
  header units (`import <vector>;`)
- Starting a program that is linked with `-static`
- Counting patched functions with `--coverage` or `-fprofile-generate`
- Windows and Intel Macs

These need a restart: a new field in a struct without [hooks](hooks.md), a new field in
the `promise_type` of a coroutine, an edit for a [coroutine](patching.md#coroutines) that
waits already, and new parameters of `main`.
