<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# When hcc refuses

If a patch could break the program, or have no effect, hcc leaves the program as
it is, says `not patched`, and gives the reason. Mostly a [restart](restart.md) with the
change solves it. With `-build`, hcc does that by itself. Without it, press Ctrl-\ in
hcc's terminal when it suits you. A restart doesn't help if [something is
missing or there twice](#something-is-missing-or-there-twice), and hcc says so then. It
doesn't help either if a file doesn't compile, or if a
[breakpoint](#the-program-doesnt-stand-still) is in the way. A program that hcc has
[attached](commands.md#hcc-attach) to isn't restarted: start it again yourself.

So the last column is only about how to need fewer restarts. Where it is empty,
there is no better way than the restart. Names are examples. Search this page for a few
words of your message.

- [Data that has another shape](#data-that-has-another-shape)
- [Code that ran at the start](#code-that-ran-at-the-start)
- [New globals](#new-globals)
- [Thread-local variables](#thread-local-variables)
- [Something is missing, or there twice](#something-is-missing-or-there-twice)
- [Code that moved to another file](#code-that-moved-to-another-file)
- [Parameters and pointers](#parameters-and-pointers)
- [Lambdas](#lambdas)
- [Code that is running](#code-that-is-running)
- [Optimised files](#optimised-files)
- [Functions that can't be replaced](#functions-that-cant-be-replaced)
- [Shared libraries](#shared-libraries)
- [Another file isn't ready](#another-file-isnt-ready)
- [hcc can't be sure](#hcc-cant-be-sure)
- [The program doesn't stand still](#the-program-doesnt-stand-still)
- [A restart that needs a build](#a-restart-that-needs-a-build)
- [Something hcc doesn't know](#something-hcc-doesnt-know)
- [Processes that the program forked](#processes-that-the-program-forked)
- [Another instance of the program](#another-instance-of-the-program)
- [With hooks](#with-hooks)

## Data that has another shape

Objects in memory have the old layout, and new code would read them wrongly.

| Message | Why | What helps |
|---|---|---|
| `the layout of App changed` | A struct or class got, lost or moved a field | [Hooks](hooks.md#change-a-struct-and-keep-its-objects) can carry the objects over |
| `the type of speed changed`<br>`the size of table changed`<br>`table has to be at a multiple of 16 now` | A variable needs another place, more room, or means something else. Tables that are constant, or that the program [only reads](patching.md#initial-values), can get more or fewer rows | Give the new one another name: that is a new variable |
| `commands would get new memory, but the program has changed it, or uses it in code that hcc has no source of` | A table gets more rows, or something that it points to has changed. What uses the old one would go on with that | The same |
| `limit was a constant in the program, and is a variable now` | It is in a part of the memory that can't be written, or each thread has its own | The same |
| `the initial value of table changed, perhaps because of the new layout` | A table that the compiler makes for a class isn't the same any more | |
| `Pet stands for another type now: Dog, and not Cat` | `using Pet = Cat` or a `typedef` changed. The program may have objects that new code would take for the other type. hcc can't tell if there are any | |
| `the program has variables of enum State, and its values changed: Idle was 0 and is 1 now`<br>`the values of the enum of App::state changed: Idle was 0 and is 1 now` | A number in memory would mean something else | Add new values at the end. A last one that counts them may move, if its name says so: `STATE_COUNT`, `MAX`, `LAST` or `NUM` |
| `Item got or lost a destructor or copy constructor, which changes how functions pass its objects` | Old and new functions would hand each other objects in different ways | Give the type a destructor from the start, even an empty one |
| `the virtual functions of a class changed: Shape` | One was added, removed or moved. Objects point to the old table | A function that isn't virtual can be added at any time |
| `the base classes of a class changed: Circle` | Casts would go wrong | |
| `limits points to steps, which changed`<br>`the program has stored a pointer to steps, which changed`<br>`main keeps a pointer to steps, which changed` | A changed constant gets a new place, and the pointer still leads to the old one. A pointer that is stored in another form, such as an offset, [isn't found](spike-results.md#known-limits) | |

## Code that ran at the start

It won't run again, so the change would do nothing.

| Message | Why | What helps |
|---|---|---|
| `code that runs at startup changed (a global's constructor or initial value)`<br>`the order in which globals are set up changed` | A global is made by code, such as a `std::string`, and that is different now | |
| `setup changed, and it only runs at startup` | Only the code that makes globals calls it | |
| `setup ran at startup (a constructor function), and changed`<br>`a function that runs at startup was added: setup` | A function with `__attribute__((constructor))` | Have it call another function, and change that one |
| `pick ran at startup, to pick a function (ifunc or target_clones)`<br>`copy is one of several functions, picked at startup (ifunc or target_clones)` | The choice was made at the start | |
| `the parameters or the result of main changed, and nothing calls it again` | | |
| `src/part.cpp changes what the linker collects in a section` | Your program goes through a list that the linker makes, such as one of commands or tests. Only a build can add to it, or change a constant in it | |

## New globals

A new global that is made by code is set up while the program runs. Here that isn't
safe. A `static` variable inside a function always works: it is made at its first
use.

| Message | Why | What helps |
|---|---|---|
| `the new global names can't be set up while the program runs: it uses count, which the program may be using too` | Another thread could change `count` at that moment. It may use variables that the program [only reads](patching.md#initial-values) | A `static` in a function |
| `the new global names can't be set up while the program runs: it uses count, which the program may have in another form` | The compiler gave `count` another shape in the program | The same |
| `it uses count, which is new too; save them one after the other`<br>`it uses table, which changed too; save them one after the other`<br>`the new global names can't be set up together with a changed constant or new parameters: add it in a save of its own` | One needs the other to be there already | Two saves |
| `the new global limit can't be set up apart from the file's others: it is const, and they use it`<br>`the new global names can't be set up apart from the file's others: the file is optimised` | gcc makes one function for all globals of a file, and most of it ran already. The end of the message says why hcc can't cut the new part out | A `static` in a function |
| `the initial value of count has to be computed now, and would replace the current one` | It was a plain number before | |
| `the initial value of limit is a constant now, and the program hasn't set it up yet`<br>`the initial value of limit is a constant now, and threads that haven't used it yet wouldn't get it` | A `static` in a function had a computed value before, such as from a call. The function hasn't run yet, and its new code finds nothing there | |
| `setting up the new global names takes too long` | It has run for 10 seconds. The next save looks again | |
| `the new global names can't be set up while a library is loaded` | The library that is being loaded has code from before you added it | Save the file again when it is loaded |

## Thread-local variables

| Message | Why | What helps |
|---|---|---|
| `new thread-local variable: cache`<br>`new thread-local variable in an optimised file: cache`<br>`new thread-local variable that several libraries may have: cache`<br>`draw uses the new thread-local variable cache in a way that only works for those of the build` | On Linux, new ones don't work in optimised files. An `inline` one doesn't in a library, because others may have to use the same one | For an `inline` one: save a use of it in the program first, and then the one in the library |
| `there is no room for more thread-locals`<br>`the alignment of the new thread-local cache is too large` | There are 256 KiB for each thread | Put large ones on the heap |
| `the code that sets up thread-locals changed, and running threads have done that`<br>`the code that sets up new thread-locals uses cache, which the program has already` | Each thread sets up all of a file's thread-locals at once, and only once | Put the new one inside a function, or in a new file |
| `hcc doesn't know where the thread-local variable cache of a library is` | The program hasn't used it so far | |
| `the agent can't find thread-local variables` | On macOS, the program has used up its thread-specific keys (`pthread_key_create`) | |

## Something is missing, or there twice

| Message | Why | What helps |
|---|---|---|
| `the program has no compress(int), nor do its libraries` | New code calls a function that nobody has. The lines below it say what hcc has found | Write it, or save the file that has it. A new library needs a build |
| `part.cpp uses the variable level, and no file of the program has that anymore` | You deleted it, and only the running program still has it. A build would fail too, or take another one | Save the file that has the new one, or bring it back |
| `the change needs part.cpp, but that doesn't compile` | The code uses something from a new file that has a mistake now. The error of the compiler follows | Fix that file. The change goes live with it |
| `part.cpp defines it, but also main like the program, so it can't be part of it` | hcc found the function in a new file, but that belongs to another program | |
| `if it is in a new file: hotcraft can't add one to a library, only a build can`<br>`part.cpp may have it, but it is built into a library`<br>`part.cpp may have it, but it is next to the files of a library, and hotcraft can't add a file to one`<br>`draw is in new.cpp now, and only a build can add a file to a library`<br>`draw changed in new.cpp, and only a build can add a file to a library`<br>`what new.cpp does at startup changed, and only a build can add a file to a library` | [New files](patching.md#new-files) only work in the program itself | |
| `part.cpp has it, but was there before, and compile_commands.json doesn't have it. If it belongs to the program, save it` | | Save it |
| `part.cpp may have it, but doesn't compile` | The compiler's message follows | |
| `the compiler options of part.cpp changed: -O2` | Your build changed, and running code has the old options | |
| `the program was built from part.cpp before compile_commands.json had it` | hcc didn't watch the file then, so the program may have an earlier version of it. With `-build`, hcc builds again at once. Without, it refuses the next change to the file | Build and start the program again |
| `part.cpp imports or exports other modules than in the build` | The order in which files are compiled and start depends on its C++20 modules, and only your build works that out | |
| `draw is in a.cpp and in b.cpp, and only one of them can be part of the program`<br>`draw is in a.cpp and b.cpp now, and only one of them can be part of the program`<br>`draw changed, and is in b.cpp too now` | Both have it, so your build would fail | Remove one |
| `draw is in part.cpp now, and the program uses the one of a library`<br>`draw is in part.cpp, and in a library too`<br>`draw is in part.cpp now, and libplug.so has one too, which the loader may take`<br>`draw isn't in part.cpp any more, and libplug.so has one too, which the program would use then`<br>`another library or the program itself has draw too, and the loader took that one` | Two have the same name, and calls would go to another one than before, or not to yours | Give one another name |
| `the program was linked without draw, which is in part.cpp now` | It was only declared `weak` so far, and old code goes on without it | |
| `the program has __wrap_malloc, so the linker may have calls of malloc go there (--wrap)` | hcc can't know where the call should go | |
| `a.cpp and b.cpp each have a function Timer::start(), and the program has only one of them. Give one of them another name` | Two classes share a name, and one of them already gets the other's functions | Give one another name |
| `a.cpp and b.cpp each have a function Timer::start(), and a new build would use only one of them, also in libplug.so. Give one of them another name` | The same with a library: the loader would take one of the two for both | Give one another name |
| `draw stands for something else now (an alias)` | Old code goes on using the function that it stood for | |
| `there are several static variables like count, and it isn't clear which is which now`<br>`there are several draw::Row, and it isn't clear which is which now` | One function has several variables or classes with this name, and their blocks changed places, or more than one of the blocks changed. If the variables aren't in one file that hcc can read, as with an `#include` in the function, any change of the function is refused | Change one block at a time, or give them different names |
| `the names of variables like hits_… in draw come from __LINE__ or __COUNTER__, and it isn't clear which is which now` | A macro makes these names, so hcc tells the variables apart by the text of their statements. Several of those changed at once, or one was added next to another with the same text | Change one statement at a time |
| `the compiler only numbered the variable count, and it isn't clear which is which now` | In an optimised file, the debug information doesn't say where this variable belongs | Give it a name of its own, or compile the file without optimisation |
| `there are several static variables like count, and one was added or removed`<br>`there are several draw::Row, and one was added or removed` | One function has several variables or types with this name, and hcc can't tell which is which | Give them different names |
| `elements of devs changed places or were replaced, and what they have in unnamed arrays or structs would go to another one`<br>`an unnamed array or struct in devs may have another place now, and its value would be lost` | In C, a constant table can have `(int[1]){0}` in its rows. hcc tells these apart by the row, and a row by its texts, or without any by its other values. If only one text in the table changed, a number that no other row has is enough. It is the same for a C++ table that has a reference to a temporary object in its rows | Add rows at the end, or give the arrays names |
| `a temporary object that devs refers to is another one now, and its value would be lost` | In C++, a constant with references, such as `long &&total`, keeps temporary objects. Compilers only number them, and an edit gave one the number of another | Give the objects names |
| `nothing says which variable leads to an unnamed array or struct, and code that uses one changed` | The same, but an optimising compiler left the table out of the program | Give the arrays names |

## Code that moved to another file

This works, except here:

| Message | Why | What helps |
|---|---|---|
| `the layout of table changed, and whether it is static, in the same save`<br>`a layout changed, and functions or variables moved to another file in the same save` | Too much at once | Two saves |
| `count in a.cpp may be the new count in b.cpp, and its value would be lost`<br>`draw(int)::count in a.cpp may be the new draw(int, int)::count in a.cpp, and its value would be lost` | Several files or functions lost or got a variable with this name, or it is in another namespace, class or function now, or in a lambda, or the file is optimised. hcc can't tell whether it's the same one | One change at a time, or another name for the new one |
| `draw is in part.cpp now, and main.cpp is optimised`<br>`draw is in part.cpp now, and main.cpp runs without optimisation only for now` | Works at `-O0` only. The second is after [`hcc deoptimize`](restart.md#optimised-code-in-a-debugger) | |
| `draw is in the section commands now, with others` | Only the linker can put it there | |
| `draw has moved, and another part of the program uses it too` | hcc can't change that part, for example a library | |

## Parameters and pointers

New parameters are fine if hcc can bring all callers along.

| Message | Why | What helps |
|---|---|---|
| `the parameters or the result of draw changed, and frame takes its address`<br>`the parameters or the result of draw changed, and handlers points to it` | Something may still call it the old way | Add a new function, and keep the old one until the next restart |
| `the parameters or the result of draw changed, and hcc can't read all of .data, where something may use it` | The program gave back a part of its own memory | The same |
| `the parameters or the result of draw changed, and libplug.so, which hcc has no source of, uses it`<br>`the parameters or the result of draw changed, and something that hcc has no source of uses it`<br>`the parameters or the result of draw changed, and other code may have found it by its name (dlsym, dlopen)` | The same | The same |
| `the parameters or the result of draw changed, and frame in main.cpp still calls it the old way` | C allows that, and it would go wrong | Declare the function in a header that both files include |

## Lambdas

You can add, change, move and remove lambdas. A lambda that is stored somewhere has
the old captures, and gets the new code. The end of each message names the
function, or says `outside of functions`.

| Message | Why | What helps |
|---|---|---|
| `the captures of a lambda changed: step()`<br>`the parameters of a lambda changed: step()` | Those that exist were made for the old ones | |
| `several lambdas changed at once, and hotcraft can't tell them apart: step()`<br>`several unnamed types changed at once, and hotcraft can't tell them apart: step()`<br>`a lambda changed, and there were others just like it: step()`<br>`a lambda was added or removed, and others with static variables are just like it: step()` | They have no names, and look too much alike | Change one, save, then the next |
| `a lambda changed in different ways in the files that have it: step()` | It is in a header, and an `#ifdef` or macro makes it different | |
| `a lambda changed, and there is no debug information about its captures: step()` | | Build with `-g` |
| `a lambda was added, removed or moved, and hotcraft can't read the name _ZN4stepEv` | A form of name that hcc doesn't know | [Report it](troubleshooting.md#report-a-problem) |

## Code that is running

hcc leads a loop that never ends, such as the one in `main`, to its new code. If it
can't, only a restart gets the change in. hcc then says:

`main runs until the program ends, and can't go on in its new code: line 12 changed`

What helps in all of these cases: move the inside of the loop into a function of its
own. Then you can change all of that.

| End of the message | Why |
|---|---|
| `line 12 changed`<br>`line 12 changed, and its loop doesn't come back there`<br>`too much of it changed`<br>`it has left its loop`<br>`it has no loop` | The change is in front of the loop or behind it. That ran already, or is only reached at the end |
| `its variables would be in other places`<br>`the type of count changed`<br>`there is another count now`<br>`a temporary object has to live on, and it would be in another place`<br>`its stack frame would get too large`<br>`its stack frame would get too large for the stack of its thread` | The running call has its variables where the old code put them |
| `it was compiled in another way`<br>`its file is built with optimisation`<br>`it is built with optimisation`<br>`it has no debug information`<br>`it has no line numbers`<br>`its code is unknown`<br>`it has no code` | hcc needs `-O0 -g` for this |
| `there is no room for a jump in its loop`<br>`its loop is inside an expression`<br>`its loop is in another function's code`<br>`a register has a value there`<br>`a thread may be where the jump has to go`<br>`the new code is out of reach` | No place in the loop is safe to leave it |
| `it does something that hotcraft can't follow, such as setjmp or a computed goto`<br>`its stack frame changes its size: alloca, an array of variable size, or a large alignment`<br>`its stack frame has an unusual form`<br>`it has a function inside`<br>`it has instructions that hotcraft doesn't know`<br>`hotcraft can't tell where its variables are`<br>`hotcraft can't tell which variables it uses`<br>`its assembly code changes a register that the function doesn't save here` | The function is too unusual |
| `it is a coroutine` | It goes on with its old code. See [coroutines](patching.md#coroutines) |
| `hcc can't see whether it still runs: the stack of a thread can't be read to its start` | On macOS: the thread is on a stack that the program made (a fiber), in a signal handler, or many hundred calls deep, or a file is built with `-fomit-frame-pointer` |
| `hcc can't see whether it still runs: a process that the program forked doesn't answer` | It is stopped, or the computer is very busy |

And these:

| Message | Why | What helps |
|---|---|---|
| `a coroutine changed, and one that waits would go on in the new code: load()` | Mostly, a changed [coroutine](patching.md#coroutines) goes live. Not if it moved to another file in the same save, if a struct changed that your hooks carry over, or if a pragma or an attribute has gcc optimise it in a file with `-O0` | Save one change after the other, or have it call normal functions, and change those |
| `a layout changed, and a coroutine that waits may still use the old one: load()` | You changed `load` before. Those that began before go on in their old code | Restart |
| `the change needs a moment when none of the changed functions run, and hcc can't see which functions are running (ptrace is not available)`<br>`steps changed, and hcc can't tell what has a pointer to it: the stacks of the program's threads can't be read` | Only for optimised files, and for constants | [Allow ptrace](containers.md#ptrace), detach a debugger |
| `the change needs a moment when none of the changed functions run, and hcc can't see which ones do: main.cpp is built with -fomit-frame-pointer` | On macOS, for an optimised file | Build without that option |
| `load() is running, and its old code doesn't go with the new`<br>`load() is running and may go on with an earlier result of limit()` | hcc waited a second, and the function hasn't returned. With `-O0`, only if a function that it calls loses its `noreturn` or `noexcept`, gets or loses an attribute such as `ms_abi`, or can throw its first exception, or with gcc if it calls something outside the file for the first time, or if a pragma or an attribute has the compiler optimise something there | Build with `-O0` |
| `the program has stacks of its own (swapcontext), so hcc can't see which functions are running` | Only in optimised files | Build with `-O0` |

## Optimised files

The compiler makes one piece of code from several functions, and leaves out
variables. hcc patches every copy, or refuses. `-O0` avoids all of these. For one
file, [`hcc deoptimize`](restart.md#optimised-code-in-a-debugger) does it in the
running program.

| Message | Why |
|---|---|
| `the change is also in main(), which is running and would go on with its old code` | The compiler copied the function into `main` |
| `the optimised program has no copy of the variable count, so its value is lost`<br>`the optimised program had no copy of the variable count, so its value is lost`<br>`the optimised program keeps the variable count in another form`<br>`the compiler now stores the variable count in another way, so its value would be lost`<br>`the variable count is a constant in the program, and the new code changes it`<br>`the variable count is a constant in the new code, so its value would be lost` | The compiler found out that it needs no variable there, or only a part of it |
| `the program may still have a pointer to draw, but the new code calls it in another way`<br>`the program may still have a pointer to draw, but the new code has it only as a part of others`<br>`the program may still call draw, which the new code doesn't have, and which was compiled to fit what changed`<br>`the parameters or the result of draw changed, and the program may have a pointer to it`<br>`the parameters or the result of draw changed, and main.cpp uses it` | Old code may reach a function that has changed its ways |
| `the program hasn't used stderr before, and frame can't reach it without a new build` | Optimised code reaches the variables of a library in a way that only the linker can prepare |
| `a lambda was added, removed or moved in step()` | hcc can't tell the lambdas of an optimised file apart. It also says so if several of a function changed at once, and what is around and in them doesn't show that each stayed in its place. Change one, save, then the next |
| `load() is a coroutine, and its optimised code doesn't show what a suspended one keeps` | A constant moved that it uses, and its own code is the same |
| `a coroutine that began in the old code of load() may still wait, and that code can't go on with the new read()` | You changed `load` before, and now a function that its old code calls. hcc can't see whether one still waits. With `-O0`, this is only for the rare changes that are listed [above](#code-that-is-running) for a function that is running |
| `util.c is built with -flto, which mixes the functions of different files` | Link-time optimisation isn't supported. This also goes for `-O0` |
| `the program's code of draw can't be read` | It has instructions that hcc doesn't know |
| `load() is a coroutine, and a suspended one would go on with other code`<br>`the compiler gives the lambda step() another number without optimisation`<br>`the program may have a pointer to draw, which has no unoptimised form` | `hcc deoptimize` doesn't work for this file |
| `a lambda was added, removed or moved since util.cpp runs without optimisation, and the program may still use the ones from before` | `hcc optimize` can't put this file back. A restart does |

## Functions that can't be replaced

| Message | Why | What helps |
|---|---|---|
| `tiny is too small to redirect` | hcc writes a jump at its start, and there is no room | Build with `-O0` |
| `spin has a loop at its very start, and a call that is still in it would crash` | The jump would be in the middle of the loop | Build with `-O0` |
| `first and second have the same code in the program, and only one of them changed` | The compiler or linker made one of the two | Link the debug build without `--icf` |
| `the program has no copy of size() that can be replaced` | The compiler or the linker left nothing that could lead to the new one | Build with `-O0` |
| `run may keep addresses of its labels (&&label), which are in its old code` | A jump to one of them would mix old and new code | |
| `pick goes to a label of run, which is in its old code` | `pick` is a nested function (gcc) that uses a label of the function around it, and that one changed | Use a normal function |
| `the address of a nested function is used, and the program can't run code on its stack` | gcc makes code on the stack for this | Use a normal function |
| `the section commands has several functions, and one of them changed`<br>`the section commands has several variables, and they changed` | You placed them there by name, and the program may go through them one by one | |
| `copy.S is assembly, which hotcraft can't patch` | It only knows C and C++. The same goes for Objective-C and others | |

## Shared libraries

| Message | Why | What helps |
|---|---|---|
| `part.cpp was changed after libplug.so was built. Its edits are refused` | hcc doesn't know what the library has | Build before you start the program, or use `-build` |
| `libplug.so was replaced after the program had loaded it`<br>`the code of libplug.so isn't what its file has: a debugger has set breakpoints in it, or it was built again` | The program and the file don't fit any more | Start the program again |
| `an hcc that has ended (pid 4711) patched libplug.so at 14:05, and only that one knew what it runs now` | After [`hcc attach`](commands.md#hcc-attach). The rest of the program can still be patched | Start the program again |
| `clear would be destroyed by code of another library`<br>`it needs its own copy of clear` | Two libraries share something that would be in two places | |
| `hcc can't tell whether a new build would have one scores for the program and libplug.so, or two` | A new inline variable, a static variable of an inline function or template, or the address of an inline function. Which copy the loader takes depends on how the libraries are linked, for example with `-Bsymbolic` | Build and start again, or use `-build` |
| `the program and libplug.so each have a scores of their own, and a new build would have only one` | They were apart until this save, or the library was built after a patch had added `scores` | Build and start again, or use `-build` |
| `app has its own copy of the code that handles exceptions, and hcc can't find __register_frame in it: don't strip it, or link it without -static-libgcc` | Exceptions would end the program in new code. With `-static-libgcc`, each program and library has its own copy, which has to be told about new code | As it says |
| `another library would use scores of libplug.so, which the program can close` | It would be gone after `dlclose` | Build and start again, or use `-build` |
| `pointers to clear lead to the copy of libplug.so, which doesn't have it any more` | `clear` is an inline function that a patch added, and its address is the same in all modules | Build and start again, or use `-build` |

## Another file isn't ready

| Message | Why | What helps |
|---|---|---|
| `api.h changed, and prog.cpp, which uses it, doesn't compile` | The program still has the old `api.h` in `prog.cpp`. New code beside it could take a type or a function for something else | Correct `prog.cpp`. The save goes in along with it, or as soon as `api.h` is as it was |
| `new.cpp is gone, but main.cpp still uses draw()`<br>`main.cpp is gone, and app still has its old code`<br>`part.cpp is gone, and libgame.so still has its old code` | You changed something that the file was made from. Its code would stay as it was, and a build would fail | Put the file back, write the function elsewhere, or remove the calls. A library needs a build |
| `draw() is gone, but util.c still uses it` | A header changed that `draw` was made from. It would keep the old constants and macros of it, and a build would fail | Put `draw` back, write it elsewhere, or remove the calls |
| `api.h changed, and the program has prog.cpp as it was before` | A change of `prog.cpp` was refused earlier, and a new file uses the same new `api.h` | |
| `tools.cpp uses api.h too, and isn't in compile_commands.json`<br>`tools.cpp has its own copy of code from api.h, and isn't in compile_commands.json` | hcc can't compile `tools.cpp`, so it would keep the old constants, macros and code of `api.h` | Build and start the program again, or add `tools.cpp` to the file |
| `how.cpp uses __PIE__, which hcc can't make the same as in the build` | hcc adds options of its own, and the compiler defines this macro in another way then. Usually hcc puts that right; here the compiler didn't say what it defines, or it is a macro of another kind | Build and start the program again, or have the file use a macro of your own |

## hcc can't be sure

| Message | Why | What helps |
|---|---|---|
| `the compiler didn't list the headers of draw.c, so hcc can't tell when one of them changes` | hcc asks the compiler for that list with `-MD -MF`. A wrapper script may have dropped it | Let the script pass on all options |
| `the program has 2 source files called util.c, and hcc can't tell them apart`<br>`the project has 2 source files called util.c, and hcc can't tell which of them is in the program (is it built without -g?)` | Without debug information, the program only has their names | Build with `-g` |
| `util.c is built 2 times with different options, and hcc can't tell which of them is in the program` | For example for a program and for its tests | Build with `-g`, or give each program a build folder of its own |
| `util.cpp changed, and only a build shows whether the program has it` | On a Mac, a program doesn't mention a file of which it has nothing, such as an empty one | Nothing: hcc builds before the restart |
| `the variable count can't be found in the program, and its value would be lost`<br>`3 variables can't be found in the program, and their values would be lost: a, b, c` | The program and its sources don't fit | Build with `-O0`, and don't strip the program |
| `hcc doesn't know how util.c is compiled`<br>`util.h may be used by files that hcc can't compile, such as util.c` | The build had no reason to compile it while hcc was learning | Make a clean build once, see [Makefile](build-systems.md#makefile) |
| `util.h was changed after app was built`<br>`util.h was changed after util.c was compiled, and the build didn't notice` | The program is older than its sources, so hcc doesn't know what it has | Build again, or use `-build` |
| `app wasn't built from util.c as it is now`<br>`util.c was replaced after app was built, but it has an older time, which the build may not notice; touch it and build again first` | `mv`, `cp -p`, `tar` or `rsync` brought an old file back with its old time, and most builds only look at the time | `touch` the file and build again |
| `the program's code of draw isn't what the command for util.c in compile_commands.json gives`<br>`the size of the program's table, 40 bytes, isn't what the command for util.c in compile_commands.json gives`<br>`the layout of the program's Shape isn't what the command for util.c in compile_commands.json gives` | The program was built with other options, or from another text. New code would read the wrong memory | Build and start the program again. If that doesn't help, correct the file: it has to have the options of the build |
| `the program's code of main isn't what the command for main.c in compile_commands.json gives, and hcc can't tell whether the program has main.c at all` | The same, or the file belongs to another program that also has a `main`. Without `-g`, and sometimes with `-gsplit-dwarf`, the program doesn't say which files it has | Build it with `-g` and without `-gsplit-dwarf` |
| `hcc couldn't compare util.c with the program: it was changed meanwhile` | hcc can't tell whether the program was built with the options in `compile_commands.json` | Build again, or use `-build` |
| `Shape in draw.c isn't laid out as util.c in the program, which was built with other options`<br>`util.c in the program was built with other options, and draw.c uses util.h too` | The program was built with other options than `compile_commands.json` has. The new code of `draw.c` may use a struct in another way than the program | Build and start the program again |
| `util.c was patched before hcc knew the rest of the program, and that was wrong: spare.c includes it`<br>`util.c was patched before hcc knew the rest of the program, and that was wrong: the program has nothing of it`<br>`util.c was patched before hcc knew the rest of the program, and that was wrong: it needs other code` | A save in the first seconds can go in before hcc has [compiled every file](troubleshooting.md#it-is-slow). It is checked again afterwards. This one is in the program already, but not in every place where it belongs | Start the program again. `-build` does it for you |
| `the memory for new code is full, and no more is free near the program`<br>`the memory for new code of libgame.so is full, and no more is free near it`<br>`the memory for the jumps to new code is full` | Old patches are never removed. hcc takes more memory when it needs some, but a jump doesn't reach everywhere. It says so at 80%, and `hcc status` shows how much is used | |
| `agent: the program's memory at 0x404040 can't be read` | The program gave back a part of its own memory | |
| `agent: the program can't get more memory: Cannot allocate memory`<br>`agent: the program can't start a thread: Resource temporarily unavailable` | The program is at a limit that was set for it. hcc needs some memory and a thread in it | Raise the limit, for example with `ulimit -v` |
| `the program uses the memory that new code should get` | A jump doesn't reach everywhere, and hcc only takes memory near the program when it needs some. The program had it first | |
| `the program doesn't allow new code in its memory` | It has asked the system for that (`PR_SET_MDWE` or seccomp), or what started it has, such as `MemoryDenyWriteExecute` of systemd | Turn that off in the debug build |
| `the program restricts its own system calls (seccomp) and could be killed for a patch` | It has done that since it started, for all its threads, so also for the one that hcc has in it. hcc can't see which calls are left | Turn that off in the debug build |

## The program doesn't stand still

hcc stops all threads for a moment to put a patch in.

| Message | Why | What helps |
|---|---|---|
| `agent: the program's threads didn't stop in time` | A thread waits in the kernel, for example for a program that it starts with `vfork`, or no more signals can be sent (`ulimit -i`) | Save again, or [allow ptrace](containers.md#ptrace) |
| `agent: a thread of the program blocks signals, so it can't be stopped safely` | Without ptrace, a signal stops each thread. This one blocks even those that the C library keeps for itself, or waits for them, or the process has reset its signal handlers | [Allow ptrace](containers.md#ptrace) |
| `agent: a thread of the program has no room for a signal on its stack, so it can't be stopped safely` | The same. The thread waits on a small stack that the program made, such as that of a fiber | [Allow ptrace](containers.md#ptrace) |
| `agent: a thread of the program restricts its own system calls (seccomp) and could be killed by a signal` | Without ptrace, a thread that stands still makes some system calls | [Allow ptrace](containers.md#ptrace), or turn the restriction off in the debug build |
| `agent: the program's threads can't be listed: it has no free file descriptor, or can't see /proc` | Without ptrace, the program itself looks for its threads | `ulimit -n`, or [allow ptrace](containers.md#ptrace) |
| `agent: the program has more than 4096 threads, so they can't all be stopped` | Without ptrace, and on macOS, hcc stops no more than that | On Linux, [allow ptrace](containers.md#ptrace) |
| `a thread of the program doesn't stop: it waits in the kernel, for example for a program that it starts`<br>`a thread of the program doesn't stop` | In some calls, the kernel stops a thread only when they end. hcc tried for 5 seconds | Save again |
| `the program starts threads faster than they can be stopped` | There was no moment when all of them stood still | Save again |
| `the program closed its connection to hotcraft, or replaced itself with exec, and can't be patched anymore; restart it` | `exec` puts another program in its place, which hcc has no part in | `hcc restart`. If it starts itself again that way, use [`-children`](processes.md#a-program-that-starts-itself-again) |
| `process 1234 shares the program's memory, and hcc can't stop it` | It isn't one of the program's threads, but runs the same code: the program made it with `clone(CLONE_VM)`, or with `vfork` or `posix_spawn` and it hasn't started its own program within a second | Save again when it has ended |
| `a thread stayed at the start of a function being replaced`<br>`agent: a thread stayed at the start of a function being replaced` | It was about to run the code where the jump has to go, or a signal handler interrupted it there and it goes back when the handler ends. A garbage collector may stop threads like that | Save again |
| `hcc can't see where a thread comes back to: nothing shows where its stack ends`<br>`agent: hcc can't see where a thread comes back to: nothing shows where its stack ends` | The thread is on a stack that the program made (a coroutine), inside more than 64 MB of other memory. With ptrace, that is a problem only in code without unwind tables | Save again while it is elsewhere, [allow ptrace](containers.md#ptrace), or build with `-fasynchronous-unwind-tables` |
| `it takes too long to follow the program's calls: its unwind tables are damaged or very large` | The program stood still for 2 seconds while hcc looked where its threads come back to. Normally that takes milliseconds | Save again. If it stays like that, look for a tool in the build that changes the tables (`.eh_frame`) |
| `a debugger has a breakpoint at the start of draw; delete it and save again`<br>`a debugger has a breakpoint in the loop of main; delete it and save again`<br>`a debugger may have a breakpoint at the start of draw; detach it and save again`<br>`a debugger may have a breakpoint in the loop of main; detach it and save again` | The breakpoint is where the jump has to go. Nothing is lost, and hcc doesn't restart the program for this | Do that |
| `the change needs a moment when none of the changed functions run, and hcc can't see which ones do while a debugger is attached; detach it and save again` | The same, for an optimised file | Do that |
| `don't set a breakpoint on old lines of draw (draw.c:12): the program could crash` | Not a refusal: the patch is in. A debugger also sets a breakpoint in the old code, and there hcc's jump is in the way | [Keep it off that line](restart.md#debugger) |

## A restart that needs a build

Most restarts take the program that you built last and put your changes in, without
a build. In these cases hcc builds, or without `-build` asks you to.

| Message | Why |
|---|---|
| `draw is in part.cpp now, and libplug.so has one too, which the loader may take`<br>`draw isn't in part.cpp any more, and libplug.so has one too, which the program would use then` | Only a new build has the loader decide |
| `part.cpp is new, and the build doesn't have it`<br>`part.cpp is gone, and the build still has it`<br>`part.cpp is gone, and libgame.so still has its old code`<br>`new.cpp is gone, but main.cpp still uses draw()` | |
| `draw is also in a library`<br>`draw is also in another part of the program`<br>`draw is new, and another part of the program uses the name`<br>`draw is new, and the program can look up names in itself` | Something that hcc can't compile may use the new function |
| `a library may use draw, which moved or is gone`<br>`something in .data refers to draw, which moved or is gone`<br>`draw is gone, but util.c still uses it` | Something may still use the old one |
| `files have different versions of draw, and it isn't clear which one the linker takes`<br>`draw is defined in a.cpp and in b.cpp`<br>`a.cpp is in the program twice` | Only the linker knows |
| `the startup code of a.cpp changed, and its order isn't clear`<br>`a.cpp has its first startup code, and it isn't clear when it has to run`<br>`a.cpp has its first startup code with this priority`<br>`the startup code of a.cpp is too small to redirect`<br>`the functions that run at the start or the end changed in a.cpp`<br>`the code that runs at the end changed in a.cpp` | Globals must be set up in the order that a build gives them |
| `pick ran before the changes were there (ifunc, target_clones or .preinit_array)`<br>`table was in use before the program began`<br>`table isn't what its source says` | It was too late for the change |
| `part.cpp was changed after libgame.so was built`<br>`the compiler options of part.cpp changed after libgame.so was built` | hcc doesn't know what the library has of the file, so the new program would go on without the change |
| `table can't stay in its section`<br>`there isn't enough room for new thread-local variables` | |
| `libplug.so has the old initial value of count`<br>`the new global names of libplug.so has to be set up while that is loaded`<br>`libplug.so runs code while it is loaded, and that is still the old one` | A library that the program starts with is loaded before hcc can change it. So is one loaded later, as far as its initial values go |

## Something hcc doesn't know

Messages such as `target out of reach`, `draw is out of reach`, `draw is misaligned`,
`unsupported relocation 42`, `unwind information of draw: too long`, `draw has no entry for its unwind information`,
`draw uses something that hotcraft can't link (relocation type 42)`,
`draw.o is damaged, or hcc can't read it: index out of range`,
`draw has an instruction that hotcraft doesn't know`,
`hotcraft can't read the unwind information of draw, so an exception couldn't pass it` or
`the program has no __dso_handle` are about machine code that hcc can't handle.
Please send the output of [`hcc report`](troubleshooting.md#report-a-problem).

`the system stopped hcc in the middle of a change, and only some functions have their new
code` means that macOS had no memory left for the change, and none to take it back.
Start the program again: hcc doesn't patch it any more.

## Processes that the program forked

The program is patched, but a process that it made with [`fork`](processes.md#fork)
isn't. hcc says which one, and why. It doesn't get later patches either, so start
the program again when that matters.

| Message | Why | What helps |
|---|---|---|
| `a struct changed, and only the program's own objects were carried over` | The [hooks](hooks.md#change-a-struct-and-keep-its-objects) only ran in the program | |
| `colors points to red, which changed`<br>`draw() keeps a pointer to red, which changed`<br>`the program has stored a pointer to red, which changed` | The other process has a pointer to the old constant or function, and the program itself has none | |
| `hcc can't tell what it points to` | It started during the save | Save again |
| `it lacks libplug.so, which the new code uses`<br>`it has a libplug.so of its own`<br>`it may lack a library that the new code uses` | One of the two loaded the library after the `fork` | Load it before |
| `it loaded libplug.so itself, which was built with another api.h` | The library is from the last build, and the new code has the new `api.h`. One could take a type or a function of the other for something else | Load it before the `fork` |
| `the memory for new code is in use` | New code has to be at the same address in each of them, and the other process has something of its own there. It is rare: hcc looks for a place that forks don't use | |
| `it isn't connected to hcc` | It has only just started, wasn't made with the C library's `fork`, or hcc's library is missing in it. Or hcc's folder in `/tmp` was deleted before the `fork` | In the last case, start the program again |
| `it is in a PID namespace of its own` | hcc can't find it by its number | |
| `it doesn't answer`<br>`it was slow to connect to hcc, which can't tell any more what it lacks` | It is stopped, or the computer is very busy | |
| `hcc may not stop its threads. A debugger may be attached to it` | A patch needs all threads to stand still | Let the debugger go |

hcc also names a process that has just loaded a library itself:

- `runs old code`: only the library lacks your changes.
- `runs new code with an old library`: the two were made from different versions of a
  header. As `a library that a fork loads itself can't be patched`, hcc then builds and
  restarts the program with `-build`, and tells you to do it without.

## Another instance of the program

A script has started the program [once more](processes.md#a-script-that-starts-the-program-several-times),
and that one goes on without patches.

| Message | Why | What helps |
|---|---|---|
| `hcc edits only 9 at the same time` | Each of them is read and patched on its own | |
| `hcc has to know when to run the generate command for several programs` | Otherwise it would run for each of them | Set [`generate_from`](settings.md) |
| `hcc can't edit it: util.c was saved since the build, and hcc hasn't kept what the program has of it` | hcc has to know what a new instance starts with. It keeps that for the files that you change, but not without limit | Restart |
| `the program is one of several instances. To start all of them again, restart the first one: hcc restart -pid 42` | A single one can't be started again: only the first one, or the script, knows how | That command |

## With hooks

A program that [carries its objects over](hooks.md#change-a-struct-and-keep-its-objects)
to a new layout sees these:

| Message | What to do |
|---|---|
| `Hero changed, but its HOTCRAFT_CARRIES is new: add that first, in a save of its own` | Undo the change to the struct, save, and make it again |
| `Hero changed, and to carry it over the program needs a call of hotcraft_frame()` | Add the call, as [here](hooks.md#choose-the-moment), and start the program again |
| `Hero changed, and to carry it over the program needs a HOTCRAFT_AFTER_PATCH` | Write the hook that makes the objects again |
| `main is running and has a pointer to hero, which would get new memory`<br>`a running function may have a pointer to hero, which would get new memory` | Hooks can't change the variables of a running function. Get the pointer in the loop, after `hotcraft_frame()`. [More](hooks.md#pointers-to-variables-with-new-memory) |
| `current still has a pointer to hero, which would get new memory`<br>`the program has stored a pointer to hero, which would get new memory` | Set it to null in a HOTCRAFT_BEFORE_PATCH, and again in a HOTCRAFT_AFTER_PATCH |
| `hero would get new memory, and hcc can't tell what has a pointer to it: the stacks of the program's threads can't be read` | Restart |
| `Hero is not the same type in a.cpp and b.cpp` | Two types share the name. Rename one |
| `Hero would not be the same type in a.cpp and b.cpp` | Often an `#ifdef` that is set in one file only |
| `Hero changed, and hero can't be moved` | A thread-local variable of the type. Use a global one |
| `hero can't be moved: another part of the program has it` | A library uses the variable too |
| `Hero changed, and main.cpp is built with -O2` | Build with `-O0` |
| `Hero changed, and the program may still have a pointer to a function that was removed: Hero::jump()` | Keep the function until the next restart |
| `a layout changed, and the program doesn't say where draw ends` | The function comes from assembly or a stripped file |
| `a layout changed, and code that may use the old one is still running: main` | Move local variables of the type from that function to a global or the heap |
| `a layout changed, and the stacks of the threads can't be read` | hcc needs ptrace for this, see [containers](containers.md#ptrace) |
| `a layout changed, and the stacks of the threads can't be read: main.cpp is built with -fomit-frame-pointer` | On macOS. Build without that option |
| `a layout changed, and a thread waits after a crash` | Correct the crash first |
| `heroes holds the address of hero, which moves` | Set that pointer in the hook, not in the initial value |
| `the objects in heroes are destroyed at exit, which can't be changed` | An array of a type with a destructor. Use a `std::vector`, or make them on the heap |
| `hero has no old version to compare with` | The variable is new in this file. Save it before you change the type |
| `the program has no copy of the destructor of Hero that can be replaced` | Build with `-O0` |
| `hcc can't tell whether the program destroys heroes at exit` | On macOS, hcc reads that from the code that sets up the object, and here it couldn't. Make the object on the heap |
| `the linker left the hook hero out of the program` | Nothing used the file's code. Link without `--gc-sections` |

These come when a hook doesn't end or the program doesn't get to its safe moment:

| Message | What to do |
|---|---|
| `waiting for hotcraft_frame(): the program is only patched when it calls it` | Nothing, if the call is still to come. The patch goes in then |
| `the hook hero hasn't returned after 5s, so nothing was patched` | Find out what it waits for, often a lock |
| `the hook hero is still running, since an earlier patch` | The same. Until it ends, nothing can be patched |
