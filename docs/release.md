<a href="../README.md"><img src="logo.svg" alt="hotcraft" width="200"></a>

# Making a release

`packaging/release.sh 0.1.0` builds what a release has, in `dist`: an archive for
each system, `SHA256SUMS`, and the Homebrew formula with its version and
checksums filled in. The `release` workflow runs it, then the whole of CI, and
puts the result in a draft release. It starts by hand only, and only from `main`.
It takes about 45 minutes.

## Steps

1. In `CHANGELOG.md`, give what is under "Unreleased" the version and the date.
2. Start the workflow under Actions → release → Run workflow, with a version
   such as `0.1.0`, or with
   `gh workflow run release.yml -f version=0.1.0`.
3. Look at the draft under Releases. Try the Mac archive on a Mac, and replace the
   notes by what `CHANGELOG.md` says. To start over, delete the draft first.
4. Publish it. That creates the tag `v0.1.0`, on the commit that was built.
5. Put the release's `hotcraft.rb` into the public repository `homebrew-tap` as
   `Formula/hotcraft.rb`, and push. Then `brew install hamdiwanis/tap/hotcraft` and `brew test hotcraft`.

The [website](https://hamdiwanis.github.io/hotcraft/) shows the pages of `docs`, and
its menu shows the newest version in `CHANGELOG.md`. The `docs` workflow publishes
it on every push to `main` that changes them. To see it on your computer, run
`npm ci` and `npm run dev` in `docs`.

The VS Code extension has a version of its own. Its
[README](../editors/vscode/README.md#publishing) says how to publish it.

## Another system

Add it to `platforms` in `packaging/release.sh`, and its block to
`packaging/homebrew/hotcraft.rb`. The script stops if the formula names a system
that it didn't build.

## What was tried

Homebrew on Linux x86-64 (its `main` of 24 December 2026) installs the formula
from local archives, and `brew style`, `brew audit --strict` and `brew test`
pass. On an unsupported processor it says which one is needed. That was before the
formula had Linux on ARM, which nobody has installed from Homebrew yet.

On a Mac (macOS 27.2.1, Apple M3 Pro), `packaging/release.sh` builds the archives,
and Homebrew installs the formula from a local tap. `brew style`, `brew audit
--strict` and `brew test` pass, and the installed `hcc` patched a program.

The workflow made 0.1.0. On the Mac, `brew install hamdiwanis/tap/hotcraft`, `brew test
hotcraft`, the download with `curl` and `go install` work with it. Not tried: an install of
it from Homebrew on Linux.

The Mac program has only the signature that Go gives it. macOS refuses such a
program if a browser downloaded it, not if `curl` or Homebrew did.
