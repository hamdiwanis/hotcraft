<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# Hooks and a safe moment

hotcraft works without any change to your program. If you want more control, copy
[include/hotcraft.h](../include/hotcraft.h) into your project. It is one small
header for C99 and C++11, with nothing to link. Without `hcc` its calls do
nothing, so it can stay in your code.

## Choose the moment

```c
#include "hotcraft.h"

while (running) {
	frame();
	hotcraft_frame();
}
```

A program that calls `hotcraft_frame()` is only patched during that call, so a
frame never runs half old and half new code. The call waits until the patch is
in, which takes about a millisecond plus the time of your hooks. The other
threads run on, and stand still only while the functions are switched.

- Call it from one thread, usually the one with the main loop.
- If the call doesn't come within a second, hotcraft says "waiting for
  hotcraft_frame()" and puts the patch in as soon as it does.
- hotcraft waits if your code calls it anywhere, even if this run of the program
  never gets there.
- If a thread waits after a crash and the call doesn't come within a second, the
  fix is patched in without it.
- Processes that the program makes with `fork` are patched at any moment, and
  without hooks.
- If several programs share one `hcc`, a save goes in when all of them can take
  it. Those that are already in the call wait there for up to a second.

## Run code before and after

```c
HOTCRAFT_BEFORE_PATCH(sound) { pause_sound(); }

HOTCRAFT_AFTER_PATCH(sound) {
	printf("%d functions changed, the first is %s\n", patch->count, patch->functions[0]);
	resume_sound();
}
```

- The name is yours. It has to be unique in the program or library, for each of
  the two kinds. Hooks can be in several files, and run in the order of their names.
- Hooks before a patch run the old code, and hooks after it the new code. So
  if you change a "before" hook, the old version runs once more. A new "after"
  hook runs for the save that brings it, a new "before" hook from the next save
  on.
- They run on the thread that is in `hotcraft_frame()`. Without that call, they
  run on a thread of their own, while your program goes on.
- They only run when a function gets new code, or a struct a new layout.
- If something goes wrong between the two, such as a thread that can't be
  stopped, the "after" hooks run too, with the old code and with `patch->failed`
  set.
- If hcc ends between the two, even by `kill -9`, the "after" hooks still run.
  `patch->failed` says whether the patch got in.
- A hook has 5 seconds. If one before the patch takes longer, nothing is
  patched. An exception that leaves a hook ends the program, and so does a crash
  in one.

## In shared libraries

The header works in libraries too. The program and each library have hooks of
their own, and all of them run for every patch. One of them has to call
`hotcraft_frame()`, no matter which.

A library that is loaded gets the changes since its build before `dlopen`
returns. That doesn't wait for `hotcraft_frame()`, and no hooks run, unless hcc
[takes too long](patching.md#shared-libraries). If a struct
in it has an old layout, it needs a new build and a restart.

## Change a struct and keep its objects

A new field in a struct normally needs a restart, because the objects in memory
have the old layout. If your hooks save these objects and make them again,
hotcraft can patch it:

```cpp
#include <new>
#include "hotcraft.h"

struct Hero { int lives = 3; int x = 0; };
static Hero hero;

HOTCRAFT_CARRIES(Hero);

static int lives, x;

HOTCRAFT_BEFORE_PATCH(hero) {
	if (!hotcraft_changed(patch, "Hero")) return;
	lives = hero.lives;
	x = hero.x;
}

HOTCRAFT_AFTER_PATCH(hero) {
	if (!hotcraft_changed(patch, "Hero")) return;
	new (&hero) Hero;
	hero.lives = lives;
	hero.x = x;
}
```

`HOTCRAFT_CARRIES` is your promise that the hooks take care of every object of
the type. hotcraft can't check that. A type that contains a `Hero` and changes
with it needs its own promise, and hotcraft names it if that is missing. Adding or
moving virtual functions works the same way. hotcraft then reminds you: "the virtual
functions of Hero changed: an object that the hooks didn't make again can crash the
program".

What the hooks have to do:

- **Save into something that doesn't change**, so not into another `Hero`.
- **Construct variables first.** Global and static variables of the type get new
  memory, which holds their constant initial value or zeros. hotcraft lists them.
  A static variable in a function is constructed when the function runs next.
- **Clear pointers to such variables, and set them again.** They would lead to the
  old memory. Set them to null before the patch, and to the new address after it.
- **Delete objects on the heap before the patch**, and create them after it.
  Replace a `std::vector` of them by an empty one, so that its old memory is
  gone too.
- **Leave out what others read.** Another program that shares the memory, and a
  file that holds the objects as they are, still have the old layout.
- **Keep other threads away** from the objects, for example with a mutex that
  you lock before the patch and unlock after it.
- **Forks are left behind.** hotcraft doesn't patch a process that the program
  forked before such a change anymore, and says so.
- **Mind `patch->failed`.** Then the old code runs on: the layout is the old one,
  and variables are where they were. The example does the right thing.

At exit, neither the old nor the new copy of a moved variable is destroyed.

### Pointers to variables with new memory

Before anything changes, hotcraft looks for pointers to the old memory. If it
finds one, it doesn't patch and says who has it:

- **A function that is running**, in any thread. No hook can change its
  variables. This is refused, before your hooks run:

  ```cpp
  int main() {
  	Hero &h = get_hero();
  	for (;;) {
  		hotcraft_frame();
  		update(h);
  	}
  }
  ```

  Call `get_hero()` in the loop instead, after `hotcraft_frame()`. Pointers that
  get a new value there are fine.
- **Anything else in memory**: globals, `static` references in functions, objects
  on the heap, thread-local variables. It looks once your "before" hooks have
  run, so what they set to null doesn't count. If it refuses, the "after" hooks
  run with `patch->failed` set.

If hotcraft isn't sure, it refuses. So it may name a pointer that nobody uses
anymore: in memory that the program has freed, or in an object that a running
function made for one line. Set pointers to null before you free what holds them.

The rest is up to you. hotcraft doesn't find:

- objects that your hooks forgot. One with virtual functions still has the
  old table of them: its next virtual call crashes or runs another function. In memory,
  hotcraft can't tell such an object from one that you deleted
- pointers to objects on the heap that your hooks make again. `main` can't keep
  one of those either
- pointers in another form: compressed, or as bytes in a local array of `char`
- pointers to the end of an array
- pointers in files, in other processes, or that the system keeps, for example
  with `epoll`
- what another thread reads while the patch goes in, if you don't keep it away

hotcraft patches such a change only during `hotcraft_frame()`, and only if no
thread waits after a crash or is in a function that it replaces. So `main` can't have a local `Hero`
if it also calls `hotcraft_frame()`; put it in a global, or on the heap. A
coroutine or fiber that is waiting is invisible to hotcraft: make sure that none
of them uses the type.

These still need a restart:

- a thread-local variable of the type, or a global array of a type with a destructor
- a variable whose initial value holds the address of one that gets new memory
- a variable that another library uses too, or one in a plug-in whose destructor is
  in another library
- other base classes
- code that runs at startup and changes too
- files built with `-O1` or higher
- a removed lambda, in this save or an earlier one. A `std::function` may still hold
  it, with code for the old layout
- a function that you removed before, or gave other parameters in C++, if the program
  ever took its address in a file that knows the type: a callback, a virtual function,
  or the start of a thread. The old one would go on with the old layout. hotcraft
  doesn't see a pointer that comes from `dlsym`, a library, or assembly
- on Linux, a system without ptrace, which [some containers](containers.md#ptrace) forbid
