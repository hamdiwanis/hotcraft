<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# Getting started

You need Linux on x86-64 or a Mac with Apple silicon, gcc or clang, and
[`hcc`](../README.md#install), hotcraft's command.

## See it work

Save this as `main.c`:

```c
#include <stdio.h>
#include <unistd.h>

static int count;

static void step(void) {
	printf("%d: hello\n", ++count);
}

int main(void) {
	for (;;) {
		step();
		sleep(1);
	}
}
```

Start it with hcc, and tell hcc how it is built:

```bash
hcc run -build "cc -g -O0 main.c -o app" -- ./app
```

While it runs, change `hello` in your editor and save. hcc says `patched step`,
and the next line has the new text. The count goes on: the program didn't start
again, and everything it had in memory is still there.

Ctrl-C ends the program and hcc.

## Your own program

1. Make a debug build, with `-g -O0`.
2. Find [your build system](build-systems.md), and start the program as it says there.
3. If something is wrong, put `doctor` in place of `run`. It checks the computer
   and the program, and says [what to do](troubleshooting.md).

Then put what you typed into a [settings file](settings.md), and `hcc run` alone
is enough from then on.

## What hcc says

| Sign | What it means |
|---|---|
| `✓ patched` | The functions it names have their new code |
| `· not run since the patch` | Nothing has called these functions yet. Maybe they only run at startup |
| `· no function changed` | Nothing had to be patched, for example after a change in a comment |
| `↻ not patched` | A patch isn't safe. hcc says why, and with `-build` it starts the program again with the change. See [when hcc refuses](refusals.md) |
| `✗ compile error` | The program goes on with its old code. Correct the mistake and save again |
| `✗ the program crashed` | It waits. Save the fix, and it [goes on](restart.md#crash) |

A function gets its new code when it is called the next time. A loop in `main` that
is running goes on in the new code too, if the change is [inside the
loop](patching.md#a-loop-that-never-ends).
