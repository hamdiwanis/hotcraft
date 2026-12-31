<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# Recipes

Small projects to copy from, one for each library. Go into the folder of one,
set it up and start it:

```bash
cmake -B build -DCMAKE_BUILD_TYPE=Debug
hcc run
```

The `hotcraft.json` in the folder names the program and the build. Make the
changes in the tables one after the other, each with a save, and see what hcc
says.

All of this was run on Ubuntu 24.04 and 26.04 with gcc and clang, and on macOS 27.2
with Apple's clang.

Two things are the same everywhere:

- **What ran once doesn't run again.** A new window title, button text or layout
  is patched, but nobody calls the function that makes the window a second time.
  Press Ctrl-\ in hcc's terminal to start the program again.
- **One round of the main loop is a function of its own.** Then everything in it can
  be changed. Changes in `main` itself [don't always work](patching.md#a-loop-that-never-ends).

## SDL3

[examples/sdl3](../examples/sdl3). Needs `libsdl3-dev`, or `brew install sdl3`.

SDL's callbacks (`SDL_MAIN_USE_CALLBACKS`) fit well: the loop is in SDL, and it
calls your functions again for each frame.

| File | Change | hcc says | What you see |
|---|---|---|---|
| `main.c` | `0x20, 0x30, 0x40` → `0x80, 0x20, 0x40` | `patched draw` | A red background |
| `main.c` | `app->x += 2` → `app->x += 12` | `patched move` | The square is faster. It goes on from where it was |
| `main.c` | `float x;` → `float x, y;` | `the layout of App changed` | The program starts again, with the new field |

There is a whole game to edit in [examples/game](../examples/game).

## raylib

[examples/raylib](../examples/raylib). CMake fetches raylib 5.5.

| File | Change | hcc says | What you see |
|---|---|---|---|
| `main.c` | `0x203040ff` → `0x802040ff` | `patched frame` | A red background |
| `main.c` | `EndDrawing();` → `DrawText(TextFormat("%.0f", ball.x), 20, 20, 40, WHITE); EndDrawing();` | `patched frame` | The ball's position in numbers |
| `main.c` | `SetTargetFPS(60)` → `SetTargetFPS(30)` | `main runs until the program ends, and can't go on in its new code` | The program starts again, and the ball is slower. That call is in front of the loop, so it was over |

raylib's own examples have everything in `main`. hcc can change most of what is in
their loop too, but moving that into a function, as here, is safer.

## Dear ImGui with GLFW

[examples/imgui](../examples/imgui). Needs `libglfw3-dev`, or `brew install glfw`.
CMake fetches Dear ImGui 1.92.5.

Your windows are described again in each frame, so nearly every change to them
shows at once. Open tree nodes, scroll positions and text fields stay as they are.

| File | Change | hcc says | What you see |
|---|---|---|---|
| `main.cpp` | `glClearColor(background.x, background.y, background.z, 1);` → `glClearColor(background.x * 4, 0.125f, background.z, 1);` | `patched frame()` | A red background |
| `main.cpp` | `ImGui::Text("%d clicks", clicks);` → `ImGui::SliderInt("Clicks", &clicks, 0, 100);` | `patched ui()` | A slider instead of the text |
| `main.cpp` | `background = {0.125f` → `background = {0.5f` | `kept the current value of background` | Nothing. A variable keeps its value; the new one counts from the next start on |

## Qt 6

[examples/qt](../examples/qt), with Qt Widgets. Needs `qt6-base-dev`, or
`brew install qt`.

Qt's `moc` makes code from your headers. The project's `hotcraft.json` has two
lines for it, so that hcc runs `moc` when `window.h` was saved:

```json
"generate": "cmake --build build --target app_autogen",
"generate_from": ["window.h"]
```

Without them, hcc compiles with the old output of `moc`, and a slot that you add
can't be called by its name. In your project, the target is the name of yours
with `_autogen`, and the list has your headers with `Q_OBJECT`, such as
`"src/*.h"`.

| File | Change | hcc says | What you see |
|---|---|---|---|
| `window.cpp` | `0x203040` → `0x802040` | `patched Window::paintEvent()` | A red background |
| `window.cpp` | `clicks++;` → `clicks += 10;` | `patched Window::click()` | Each click counts ten. The number goes on from where it was |
| `window.h` | `void click();` → `void click(); void other() {}` | `not patched, a restart is needed` | The program starts again: a new slot or signal changes the class's tables |

Text in a constructor, such as the button's, shows in windows that are opened
after the save.

## GTK 4

[examples/gtk](../examples/gtk). Needs `libgtk-4-dev`, or `brew install gtk4`.

Signal handlers and drawing functions are called through pointers. That is no
problem: the old function leads to the new one.

| File | Change | hcc says | What you see |
|---|---|---|---|
| `main.c` | `cr, 0.125, 0.1875, 0.25` → `cr, 0.5, 0.125, 0.25` | `patched draw` | A red background |
| `main.c` | `app->clicks++;` → `app->clicks += 10;` | `patched click` | Each click counts ten |
| `main.c` | `int clicks;` → `int clicks, more;` | `the layout of App changed` | The program starts again |

A new `g_signal_connect` in `activate` counts from the next start on.
