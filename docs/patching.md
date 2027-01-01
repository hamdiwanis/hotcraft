<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# What can be patched

These changes go live at the next save, and the program keeps its memory:

- the body of any function, also in headers, templates and classes
- new functions, and functions with other parameters
- new variables, constants and texts, also objects such as a `std::string`
- the [initial value](#initial-values) of a variable that the program only reads
- lambdas: new ones, changed ones, moved and removed
- [coroutines](#coroutines), for those that begin after the save
- functions that move to another file, and [new files](#new-files)
- your [shared libraries](#shared-libraries), also those that the program loads later
- a [loop that never ends](#a-loop-that-never-ends), such as the one in `main`

If a patch isn't safe or would do nothing, hcc doesn't make it, and says why. The
most common reason is a new field in a struct: objects in memory don't have it.
The program then [starts again](restart.md) with the change. [When hcc
refuses](refusals.md) explains every reason, and [limits](limits.md) says what hcc
doesn't notice.

Three things surprise people at first:

- **A variable keeps its value** if the program may have changed it. If you change
  `int lives = 3;` to `5`, the program goes on with the value it has, and hcc says
  `kept the current value of`. See [initial values](#initial-values).
- **What ran once doesn't run again.** A change in the code that opens a window is
  patched, but the window is open already.
- **hcc doesn't know what a number was used for.** After `#define SLOTS 4` becomes
  `8`, new code counts to 8, but memory from `malloc(SLOTS)` is still as small as it
  was. The same goes for a variable with a new initial value. Restart after such a change.

Undoing a save, or switching back to another branch, goes live without a compile: hcc keeps
the last 20 results of each file, up to 200 MB for all files together.

Old code stays in the program's memory, because something may still use it. A save
takes 4 KiB or more, on a Mac 16 KiB. `hcc status` shows how much is used. If hcc
says that no more is free, start the program again.

## A loop that never ends

A call that is running goes on with its old code, and the next call gets the new one.
A main loop is never called again, so hcc leads it to the new code while it runs, and says
`patched main, and moved its running loop to the new code`.

That works if the change is inside the loop. A change in front of it has no effect
any more, so that needs a restart. If you put what happens in one round into a
function of its own, you can change all of it.

## Initial values

If the program only reads a variable, a new initial value goes live at once. So you can
tune numbers such as `static float speed = 5;`, texts such as
`static const char *title = "one";`, and tables and structs of them. hcc says
`speed has its new initial value now`.

Otherwise the variable keeps the value it has until a restart, because the new one could
undo what the program did. That is so if

- code sets the variable, or passes its address on. A pointer to it in a local variable, as
  in `struct enemy *e = &enemies[i];`, is fine if the function only reads through that. hcc
  looks at all code that could use the variable, not only at what ran
- it is larger than 64 KiB, thread-local, or in a file that is built with optimisation
- a function that still runs its old code uses it, and changed in the same save
- something that hcc has no source of uses it, or could find it by its name.

What the program has copied from the variable before, such as a pointer to the old text,
stays as it is.

Under the same conditions, an array can get more or fewer elements, such as another command
in a table of commands. It then gets new memory, and hcc loads every function that uses it
again. It is the same if the array points to a constant that changed, as a menu does to its
items. Otherwise, that needs a restart. A `const` array always can, as nothing changes it.

## Coroutines

A coroutine that waits has its variables where its old code put them. So it goes on with
the old code until it ends, and those that begin after the save have the new code. hcc
says so with the patch: `coroutines that began before go on in their old code until they
end: load()`. One that never ends gets the edit with a restart, and so does one that
[crashed](restart.md#crash). To change more without one, have it call normal functions:
those change for all coroutines.

## New files

A new source file goes live as soon as something calls a function in it, even if your
build doesn't know the file yet. hcc then compiles it like its neighbours, and says so. Add
it to your build all the same: a restart needs that.

If your build writes a new `compile_commands.json`, hcc reads it again. It does the same
if you change a file that a command reads options from: `@FILE`, `--config=./FILE` or
`-specs=FILE`. If hcc learned the commands from your build, that takes a new build.

## Shared libraries

The libraries of your project are patched like the program. An edit to one that isn't
loaded goes live when it is, before `dlopen` returns. If something has to be compiled for
that first, the program waits 5 seconds at most. Then the library runs its old code until
hcc says that it is patched. If hcc refused an edit, or it doesn't compile, a library that
is loaded later doesn't get it either. A new file can't join a library while the program
runs. So if you rename a source of a library, its next edit needs a build, and hcc says so.

A library that is loaded can need a restart, for example because its structs have another
layout than those of the program. hcc can't stop the program from using it. From `a
restart is needed` until the new build is ready, the program goes on with the new library
and the old layout, as it would without hotcraft. Don't rely on what it does in that time:
it can show wrong values or crash. Without `-build`, or if the build fails, it stays that
way until you start the program again.

## Optimised builds

Use a debug build, `-g -O0`, if you can. With `-O1` or higher, the compiler copies
functions into others and leaves out variables. hcc then patches every copy, or
refuses the save. In a small test program, four of nine edits were refused at
`-O2`, and none at `-O0`. The [measurements](spike-results.md#optimised-builds-and-builds-without--g) have more.
Builds with link-time optimisation (`-flto`) can't be patched.
