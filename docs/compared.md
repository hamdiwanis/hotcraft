<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# Compared with other tools

As of 25 December 2026. What is said about other tools is from their own pages,
which are linked. None of them was run for this. If something is wrong or out of
date, please open an [issue](https://github.com/hamdiwanis/hotcraft/issues).

## Which one for you

- **On Windows, Xbox or PlayStation:** [Live++](https://liveplusplus.tech/). It has
  been used on large games for years, and does much that hotcraft doesn't.
- **With Visual Studio on Windows:** its own
  [Hot Reload](https://learn.microsoft.com/en-us/visualstudio/debugger/edit-and-continue-visual-cpp)
  may be enough.
- **In Unreal Engine on Windows:** its
  [Live Coding](https://dev.epicgames.com/documentation/en-us/unreal-engine/using-live-coding-to-recompile-unreal-engine-applications-at-runtime).
- **On Linux, or a Mac with Apple silicon:** hotcraft, best with a debug build. It
  is young, so expect mistakes.

## hotcraft and Live++

Live++ 2.11.5, from its [documentation](https://liveplusplus.tech/docs/documentation.html)
and [release notes](https://liveplusplus.tech/releases.html).

| | Live++ | hotcraft |
|---|---|---|
| Systems | Windows, Xbox, PlayStation. Linux is ["under investigation"](https://liveplusplus.tech/roadmap.html); its maker [wrote](https://github.com/MolecularMatters/lpp_public/issues/14) in 2025 that work on it would start in 2026 | Linux x86-64 and arm64, macOS arm64 |
| Change to the program | A few lines of code and build options | None |
| Edit a program that is already running | Only with its agent in it | Yes |
| A struct changes | Hooks that you write | Hooks that you write; without them it restarts, or refuses |
| A function that never returns, such as a main loop | [Keeps its old code](https://liveplusplus.tech/docs/documentation.html#limitation_functions_on_the_stack) | Goes on in the new code if the change is inside the loop, otherwise it restarts or says so |
| Changes that aren't safe | The documentation names no refusal | Refused with a reason, before anything is patched |
| Shared libraries | Yes | Yes |
| A variable gets another initial value | [Makes no difference](https://liveplusplus.tech/docs/documentation.html#considerations_mutable_data); only a changed constant goes live | Goes live if the program [only reads the variable](patching.md#initial-values) |
| New thread-local variables | [Not supported](https://liveplusplus.tech/docs/documentation.html#limitation_thread_local_storage) | Yes, but not in shared libraries, and on Linux not in optimised files |
| Unity builds | [Splits them](https://liveplusplus.tech/docs/documentation.html#unity_file_splitting), so a save compiles only the file that changed | Compiles only the part of the file that changed, if the edit is inside plain functions, and the whole unity file otherwise |
| C++20 coroutines | Its documentation doesn't mention them | Go live, for those that [begin after the save](patching.md#coroutines) |
| C++20 modules | Its documentation doesn't mention them | Yes, without header units |
| Optimised builds | Yes, but not with link-time optimisation | Refuses more changes than in a debug build. Not with link-time optimisation |
| Optimisation off for one file | Yes | Yes, with [`hcc deoptimize`](restart.md#optimised-code-in-a-debugger) |
| New globals with a constructor | Not with Clang | Restarts if they use variables that the program changes |
| Choose the moment of the patch | Yes | Yes, with an [optional header](hooks.md#choose-the-moment) |
| Breakpoints in patched code | Yes | Yes, with gdb and lldb |
| After a crash | Skips the instruction or leaves the function, and goes on | Runs the corrected function again or leaves it, and goes on. Starts again if that isn't safe |
| Restart | With the changes, without linking | With the changes, mostly without a build |
| Several processes at once | Yes, also on other machines | [Several programs of one hcc, and what they fork](processes.md), on this machine |
| Editors | Extensions for Visual Studio, Rider and 10x | Any editor. An extension for VS Code, not in its store yet |
| Price | [€119 a year](https://liveplusplus.tech/pricing.html) for one person, €199 for each user in a company | Free, Apache-2.0 |
| Network | Contacts a licence server | [Opens no connection](../README.md#what-it-leaves-on-your-computer) |

## Others on Linux and macOS

| Tool | How it differs from hotcraft |
|---|---|
| [jet-live](https://github.com/ddovod/jet-live) | Also for macOS on Apple silicon. You add a library to the program and call it, with its compiler and linker flags |
| [HotPP](https://github.com/KlemenPl/HotPP) 1.2.0 | Also for Windows. You add an agent, two calls and compiler flags. When a struct's layout changes, it warns and patches |
| [hrcpp](https://github.com/0xStackRover/hrcpp) | Its command needs no change to the code, but builds the program with flags of its own, and CMake projects in a folder of its own with `-O2`. When a type changes, it restarts the program. Used as a library, [it doesn't notice](https://github.com/0xStackRover/hrcpp#readme) a new layout of objects on the heap |
| [cr.h](https://github.com/fungos/cr) | One header. Your code goes into a shared library that is loaded again, and keeps its state in a place that you hand over. It can go back after a crash |
| [Runtime Compiled C++](https://github.com/RuntimeCompiledCPlusPlus/RuntimeCompiledCPlusPlus), [hscpp](https://github.com/jheruty/hscpp) | Your classes follow an interface, and objects are made again after a change. That allows new fields |

On Windows there are also [blink](https://github.com/crosire/blink), which attaches to
a running program as hotcraft does, and [Recode](https://www.indefiant.com/recode).
