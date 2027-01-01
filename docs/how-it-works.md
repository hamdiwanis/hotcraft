<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# How it works

`hcc` starts your program with a small library in it, the *agent*. The library
opens a socket to hcc and waits. It decides nothing: it reads and writes memory
when hcc asks. Your program isn't changed on the disk.

When you save a file:

1. **Compile.** hcc finds the source files that use it, and compiles each with the
   command of your own build. The result is a normal object file. If your compiler
   allows it, hcc has the headers precompiled by the second save. Of a unity file it then
   compiles [only a part](spike-results.md#parts-of-unity-files). If it compiled the same
   text not long ago, it takes that result.
2. **Compare.** hcc compares each function and variable with the version that the
   program has. If only addresses differ, it is the same.
3. **Check.** hcc compares the layout of every type, the virtual functions, what runs at
   startup and [more](refusals.md). If something doesn't fit the
   running program, it stops here. Nothing was touched yet.
4. **Link.** The new functions get a place in memory that the agent reserved close to
   the program: 16 MiB, and hcc takes more when that is almost full. Their calls and
   variables are connected to what the program already has. That's why your variables
   keep their values.
5. **Switch.** All threads stand still for a moment, usually less than a tenth of a
   millisecond. hcc writes a jump at the start of each old function that leads to the
   new one. Then the threads go on.

Because of the jump, function pointers and virtual calls reach the new code too.
A call that is in the old function at that moment finishes there. If it is in a loop that
never ends, hcc looks for a statement that each round passes, and puts a jump there
that leads to the same statement in the new code.

If hcc can't be sure, it refuses. With `-build` it then starts the program again: it makes the
new one wait before its own code runs, and puts all changes in. Only if that isn't
possible either does it build.

Debuggers learn about the new code in the way that is meant for programs which make code
while they run. hcc gives them the debug information of each patch.

On Linux, the threads are stopped from outside with ptrace, or with a signal [where that is
forbidden](containers.md#ptrace). On a Mac, the agent stops them from inside.

How long this takes, and how it was tested, is in the [measurements](spike-results.md).
