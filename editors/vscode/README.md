# hotcraft for VS Code

[hotcraft](https://github.com/hamdiwanis/hotcraft) patches a running C or C++
program on every save and keeps its state. This extension shows what its command
`hcc` does:

- **Compile errors** in the editor and in the Problems panel, until a save fixes
  them.
- **The status bar** says whether hcc is watching, compiling or building, how many
  functions are patched, whether they have run since, and why a restart is needed. There are no pop-ups for saves.
- **What is patched:** click the status bar to list the functions, and choose one to
  go there.
- **Choose when to patch:** after **hotcraft: Pause**, saves wait, and the status bar
  counts them. The button that appears then, or **hotcraft: Patch Now**, brings them
  in as one patch. **hotcraft: Resume** goes back to a patch with every save.
- **Restart:** the button beside it. It is missing for a program that hcc didn't
  start, as after `hcc attach`.

It finds a running `hcc run`, `hcc test` or `hcc attach` by itself, in any terminal,
if the program or its sources are in the open workspace. Otherwise it shows nothing.
It can't see an hcc that runs with `sudo`.

You need `hcc` on macOS or Linux. If it isn't in your `PATH`, set `hotcraft.hcc` in
your user settings to its full path.

## Start a program from VS Code

Put this in `.vscode/settings.json`, and run **hotcraft: Start** from the command
palette:

```json
{
  "hotcraft.program": "build/app",
  "hotcraft.args": ["--level", "3"],
  "hotcraft.build": "cmake --build build"
}
```

hcc runs in the integrated terminal then. Ctrl-C ends it, and Ctrl-\ restarts the
program. `hotcraft.compileCommands` and `hotcraft.cwd` are for projects where
`compile_commands.json` isn't beside the program, or where the program has to run in
another folder.

If the folder has a `hotcraft.json`, you need none of this: **hotcraft: Start** runs
`hcc run`, which takes everything from there. With `hotcraft.program`, the `args`, `exe`
and `and` of that file don't count.

For more than one program, use tasks:

```json
{
  "version": "2.0.0",
  "tasks": [
    { "type": "hotcraft", "label": "server", "program": "build/server", "build": "cmake --build build" },
    { "type": "hotcraft", "label": "client", "program": "build/client", "build": "cmake --build build" }
  ]
}
```

These settings run commands, so the extension does nothing in a workspace that you
haven't marked as trusted.

It is plain JavaScript without dependencies, and sends nothing anywhere.

## Working on the extension

The tests need Node 22, Go and a C
compiler:

```bash
npm test
```

They run the extension with a stand-in for VS Code, against made-up events and a
real hcc. This one runs it in a real VS Code, on Linux with `xvfb-run` in front if
there is no screen:

```bash
VSCODE=/usr/share/code/code npm run test:vscode
```

On a Mac, `VSCODE` is `/Applications/Visual Studio Code.app/Contents/MacOS/Code`.

`npx @vscode/vsce package` makes the `.vsix`, and
`code --install-extension hotcraft-0.1.0.vsix` installs it.

### Publishing

Nothing is published yet. The owner of the project has to:

1. Create a publisher on
   [marketplace.visualstudio.com/manage](https://marketplace.visualstudio.com/manage),
   and put its id in `publisher` in `package.json` if it isn't `hamdiwanis`.
2. Make the repository public first, or the links on the extension's page lead
   nowhere.
3. Raise `version` in `package.json`, run the tests, and make the `.vsix`.
4. Upload the `.vsix` on that page. For VSCodium and Cursor, upload the same file to
   [open-vsx.org](https://open-vsx.org).
