---
layout: home

hero:
  name: '<img class="hc-wordmark" src="/hotcraft/wordmark.svg" alt="hotcraft">'
  text: Hot reload for C and C++
  tagline: Save a file and the running program picks up the new code, keeping its memory, threads and open connections.
  image:
    src: /mascot.svg
    alt: ''
  actions:
    - theme: brand
      text: Get started
      link: /start
    - theme: alt
      text: Install
      link: /install
    - theme: alt
      text: GitHub
      link: https://github.com/hamdiwanis/hotcraft

features:
  - icon: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polyline points="4 17 10 11 4 5"/><line x1="12" y1="19" x2="20" y2="19"/></svg>'
    title: Nothing to add
    details: No library to link, no update() call, no splitting your program into a DLL. Start it with hcc run and edit.
  - icon: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><ellipse cx="12" cy="5" rx="9" ry="3"/><path d="M3 5v14c0 1.66 4 3 9 3s9-1.34 9-3V5"/><path d="M3 12c0 1.66 4 3 9 3s9-1.34 9-3"/></svg>'
    title: State stays
    details: It is the same process. Memory, threads and connections go on, and only the code changes.
  - icon: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z"/><polyline points="9 12 11 14 15 10"/></svg>'
    title: Says no when it must
    details: If a change can't be patched safely, hcc says why, and can start the program again with the change.
    link: /refusals
    linkText: When hcc refuses
  - icon: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8"/><path d="M3 3v5h5"/></svg>'
    title: Goes on after a crash
    details: The program waits at the crash. Save the fix, and it goes on from there or starts again.
    link: /restart#crash
    linkText: After a crash
  - icon: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m12 2 9 5v10l-9 5-9-5V7z"/><path d="M3 7l9 5 9-5"/><path d="M12 12v10"/></svg>'
    title: Works with your build
    details: CMake, Make, Meson, Bazel or your own script, with precompiled headers, unity builds and C++20 modules.
    link: /build-systems
    linkText: Your build system
  - icon: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><circle cx="12" cy="12" r="3"/><path d="M12 3v3M12 18v3M3 12h3M18 12h3"/></svg>'
    title: Debuggers keep working
    details: gdb and lldb stop, step and show variables in patched code.
    link: /restart#debugger
    linkText: With a debugger
---

<div class="hc-home">

## Three saves, one running game

Higher jumps, an evening sky, and a hat for the hero. The game never restarts.

<img src="../demo.gif" alt="Three saves change a running platformer" width="1200" height="560" loading="lazy">

## Start

Put hcc in front of your program, and tell it how you build:

```bash
brew install hamdiwanis/tap/hotcraft
hcc run -build "cmake --build build" -- build/app
```

::: warning Early, and for development only
hotcraft works best with debug builds, on Linux x86-64 and on a Mac with Apple silicon. Expect mistakes, and read [what doesn't work](/limits).
:::

</div>
