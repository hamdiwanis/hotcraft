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
  `compile_commands.json`, and your build. Read them before you start hcc in a
  project from somebody else, as you would with a Makefile. It doesn't use a
  `hotcraft.json` that another user put in a folder above yours.
- It loads a library into the program that it starts or that you attach it to,
  and changes that program's code. Whatever can reach hcc's socket can do that
  too. The socket is in a folder that only you can open. If hcc has ended and
  another user takes the path, your programs don't connect to it, unless that
  user is root.
- It builds that library itself and keeps it in its cache folder. If another user
  owns that folder or can write to it, hcc doesn't start.
- It opens no network connection. Only `hcc try` fetches something, and checks
  what it got.
