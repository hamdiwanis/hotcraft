<a href="../../README.md"><img src="../../docs/logo.svg" alt="hotcraft" width="200"></a>

# A game to edit while it runs

A small platformer in C++ and SDL3. Start it with hotcraft, then change its
rules, colours or level in your editor. Each save shows up in the running game,
and your hero stays where they are.

You need CMake and SDL3:

- on a Mac, `brew install cmake sdl3`
- on Ubuntu 25.04, Debian 13 or newer, `sudo apt install g++ cmake libsdl3-dev`
- on an older Linux,
  [build SDL3 yourself](https://github.com/libsdl-org/SDL/blob/main/INSTALL.md)

And hotcraft itself: `go build -o bin/hcc ./cmd/hcc` in the root of this
repository. Then, in this folder:

```bash
cmake -B build
../../bin/hcc run -build "cmake --build build" -- build/game
```

Move with the arrow keys or A and D, and jump with space. Tab lets the game play
itself, which is handy while you type. Esc quits.

## Things to try

| File | Change | What happens |
|---|---|---|
| `rules.cpp` | `jump_speed = 780` to `1100` | higher jumps |
| `rules.cpp` | `gravity = 2000` to `900` | a game on the moon |
| `draw.cpp` | `sky_top` to `0x2b1b4d` and `sky_bottom` to `0xff9e6d` | evening, in the clouds and hills too |
| `draw.cpp` | in `draw_hero`, add `box(x - 11, y - 43, 22, 23, 3, 0x2b2b3a);` at the end | a hat |
| `level.cpp` | draw more `=` in the map | new bricks to stand on |
| `rules.cpp` | in `move_slime`, `slime.speed * dt` to `slime.speed * dt * 3` | fast slimes |

New coins or slimes in the map appear in the next lap, because `enter_level` puts
them in place.

Then try these:

- **Make a mistake.** hotcraft shows the compiler's error and the game goes on.
- **Add a field to `Hero`.** Its objects in memory have the old layout, so this
  can't be patched. hotcraft starts the game again with the change, from the
  beginning of the level.
- **Crash it**, with `*(int *)8 = 1;` in `update` for example. The game stands
  still. Take that out again, and it goes on from there.

Everything is drawn from the few shapes in `shapes.h`: there are no image files.

## How to write a loop that can be patched

A function gets its new code the next time it is called. `main` is called only
once. [Most changes in its loop](../../docs/patching.md#a-loop-that-never-ends) go live
too, but some need a restart. That's why `main.cpp` has a function `frame` for what
happens in each round: all of it can be changed.
