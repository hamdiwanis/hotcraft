<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# Containers, WSL and CI

## Containers

hcc runs inside the container, next to the compiler and the program. In Docker's
standard settings it needs no option, no extra rights and no root user:

```bash
docker run --rm -it -v "$PWD:/work" -w /work my-image hcc run -build make -- ./app
```

The image needs gcc or clang, your build tools, and `hcc`. Editing on the
outside works as long as the folder is the same one, as with `-v` above.

This was run with Docker 29 on Linux, in Ubuntu 26.04 and Alpine 3.22, also as
another user than root, with `--cap-drop ALL` and with
`--security-opt no-new-privileges`. Podman hasn't been tried, and neither has a
folder that Docker shares from a Mac.

- **As root, with your own project:** with `-v`, the files belong to you, and in the
  container you are somebody else. `hcc run` and `hcc test` work all the same: they
  trust who owns the folder where you start them. `hcc attach` wants you to name the
  folder of `compile_commands.json` with `-p`.
  [Why](../SECURITY.md#whose-files-it-trusts).
- **Read-only containers** need one place to write, for hcc's files:
  `--tmpfs /tmp:exec -e XDG_CACHE_HOME=/tmp/cache`. Without `:exec`, Docker lets no
  library load from there.
- **Alpine** also needs the package `linux-headers`, and an `hcc` that is built
  with `CGO_ENABLED=0`, such as the one from the releases. `hcc attach` doesn't
  work there.

### ptrace

hcc uses ptrace to stop the program's threads for a patch. Docker allows it for a
program that hcc has started. If something forbids it, hcc says so, pauses
the threads with a signal, and works on. Some things are different then:

- waiting calls such as `epoll_wait` may return early after a patch
- a thread that blocks all signals without the C library makes the patch fail
- a thread that restricts its own system calls (seccomp) makes it fail too
- a thread that computes on a very small stack of the program's own, such as that of
  a fiber, can crash, unless it has a stack for signals (`sigaltstack`)
- many saves of optimised files are refused
- hcc can't tell which functions still run their old code
- a program can't [carry its objects over](hooks.md#change-a-struct-and-keep-its-objects)
  to a changed struct

`docker run --cap-add SYS_PTRACE` allows it. `hcc attach` always needs that.

### Attach

`hcc attach` has to run in the program's container too, for example with
`docker exec`. From the outside, hcc doesn't have the files that the program was
made of, and says so.

## WSL

hcc hasn't been run on WSL yet. `hcc doctor` tells whether it works on yours.
Whether a save from Windows is seen in a folder under `/mnt/c` is unknown too.
hcc looks at the files' dates and sizes itself, and needs no notice from the system.

## CI

`hcc doctor` ends with 1 if it found a `✗`: hcc can't patch programs on this machine,
can't start yours or compile its files, or the build uses `-flto`. Otherwise it ends
with 0, also when it has notes with `!`, such as `saves of util.c will be refused`. So a
step in CI, after the build, can check that hcc still works for a project as a whole:

```bash
hcc doctor -p build -build "cmake --build build" -- build/app
```

It doesn't start your program. If that isn't there, or a source is newer, the doctor
can't check how the files compile. With a build command that is only a note, because
`hcc run` builds first, so let the step come after the build.

hotcraft's own tests run on GitHub's Linux runners, and patch programs there with
gcc and with clang.
