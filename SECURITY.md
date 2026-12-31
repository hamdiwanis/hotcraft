# Security

## Report a problem

Please report it in private, not as a public issue: on GitHub, open the
repository's **Security** tab and choose **Report a vulnerability**. Only the
maintainer sees it. Say what somebody could do with it, and how to reproduce it.
`hcc report` collects your versions; read the file before you attach it.

## Supported versions

Only the latest release gets fixes. Until there is one, that is the `main`
branch.

## What to know

- hotcraft is for development. Don't run it on a server that others use.
- It runs commands from your project: those in `hotcraft.json` and
  `compile_commands.json`, those that it learned from your build, and the build
  itself. Read them before you start hcc in a project from somebody else, as you
  would with a Makefile. If another user of the computer could have written them, hcc
  refuses them: see [below](#whose-files-it-trusts).
- It loads a library into the program that it starts or that you attach it to,
  and changes that program's code. Whatever can reach hcc's socket can do that
  too. The socket is in a folder that only you can open. If hcc has ended and
  another user takes the path, your programs don't connect to it, unless that
  user is root.
- It builds that library itself and keeps it in its cache folder. If another user
  owns that folder or can write to it, hcc doesn't start.
- It opens no network connection. Only `hcc try` fetches something, and checks
  what it got.

## Whose files it trusts

Another user could put a file where hcc looks for one, to have their commands run
as you. So hcc uses such a file only if it belongs to you or to root, and not
every user can write to it. The same goes for its folder, and for a link that leads
to it. This is for `hotcraft.json`, `compile_commands.json`, what hcc learned from a
build, and the files of the build that `hcc test` uses. Otherwise hcc says who can
change the file, and what you can do.

It also trusts

- who owns the folder where you start `hcc run`, `hcc test`, `hcc doctor` or `hcc
  report`, the program, and the source of the test. What is in there runs anyway. That
  is why hcc works as root in a container, in a project that belongs to you outside.
- who owns the file or the folder that you name with `-p`.
- who called `sudo`.

`hcc attach` trusts only the last two, because a running program can be anybody's.
hcc runs the commands with its own rights. As root, name a folder with `-p` only if
its owner may be root too.

If every user can write to such a folder, as on a drive that Windows shares with
Linux, hcc trusts every user.

hcc doesn't check the folders further up, or other files that a build reads. And it
trusts your groups: who can write to your project because of a group can have hcc
run commands, as with a Makefile.
