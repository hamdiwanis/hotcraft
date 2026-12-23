"""Records docs/demo.gif: one real run of examples/game under hotcraft.

    python3 docs/demo/make.py   # needs Go, CMake, SDL3, ffmpeg and Google Chrome

The game plays itself, off screen, while this script saves the edits below at
their times. The game's picture and hotcraft's messages are what that run
gave. Only the editor and the terminal around them are drawn, by frame.html in
headless Chrome.
"""
import concurrent.futures, hashlib, json, os, re, shutil, subprocess, sys, tempfile, threading, time, urllib.parse
HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(os.path.dirname(HERE))
CHROME = os.environ.get("CHROME", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
FPS, SECONDS, ROWS = 15, 21, 24
OUT = os.path.join(REPO, "docs", "demo.gif")

EYES = "	draw_eyes(x + 6 * side, y - 8, 4.6f, 3.6f, 1.2f * side, std::fmod(game.time, 3.1f) < 0.12f);"
# When, in which file, and what: the text before the caret, what is deleted there, and what is typed.
EDITS = [
    (2.2, "rules.cpp", [("const float jump_speed = 780", "780", "1050")]),
    (6.8, "draw.cpp", [("sky_top = 0x3d9be9", "3d9be9", "2b1b4d"), ("sky_bottom = 0xdcf3ff", "dcf3ff", "ff9e6d")]),
    (12.4, "draw.cpp", [(EYES, "", "\n\tbox(x - 18, y - 24, 36, 5, 2, 0x2b2b3a);"), ("box(x - 18, y - 24, 36, 5, 2, 0x2b2b3a);", "", "\n\tbox(x - 11, y - 43, 22, 21, 3, 0x2b2b3a);")]),
]
KEY, PAUSE = 0.05, 0.35


def script(text):
    """The states of the editor: time, file, text, caret, and whether that is a save."""
    states = []
    for start, name, changes in EDITS:
        t, first = start, changes[0]
        pos = text[name].index(first[0]) + len(first[0])
        states.append((t - 1.2, name, text[name], pos, False))
        for before, old, new in changes:
            assert text[name].count(before) == 1 and before.endswith(old), before
            pos = text[name].index(before) + len(before)
            for _ in old:
                text[name], pos, t = text[name][:pos - 1] + text[name][pos:], pos - 1, t + KEY
                states.append((t, name, text[name], pos, False))
            for key in re.findall(r"\n\t|.", new):
                text[name], pos, t = text[name][:pos] + key + text[name][pos:], pos + len(key), t + KEY
                states.append((t, name, text[name], pos, False))
            t += PAUSE
        states.append((t, name, text[name], pos, True))
    return states


def record(tmp):
    """Runs the game with the edits. Returns the editor's states and hotcraft's lines, with their times."""
    game = tmp + "/game"
    shutil.copytree(REPO + "/examples/game", game, ignore=shutil.ignore_patterns("build"))
    shutil.copy(HERE + "/capture.cpp", game)
    def change(name, old, new):
        s = open(f"{game}/{name}").read()
        assert s.count(old) == 1, old
        open(f"{game}/{name}", "w").write(s.replace(old, new))
    change("CMakeLists.txt", "shapes.cpp)", "shapes.cpp capture.cpp)")
    change("main.cpp", "	draw(renderer, game);", "	void capture(SDL_Renderer *);\n	draw(renderer, game);\n	capture(renderer);")
    change("main.cpp", '"hotcraft demo", view_width, view_height', '"hotcraft demo", 1180, 664')
    subprocess.run(["go", "build", "-o", tmp + "/hotcraft", "./cmd/hotcraft"], cwd=REPO, check=True)
    os.utime(game + "/rules.cpp")  # hotcraft gets ready for the file that changed last
    subprocess.run("cmake -B build && cmake --build build", shell=True, cwd=game, check=True, stdout=subprocess.DEVNULL)
    env = dict(os.environ, SDL_VIDEODRIVER="dummy", SDL_RENDER_DRIVER="software", CAPTURE_FPS=str(FPS), CAPTURE_SECONDS=str(SECONDS), CAPTURE_TO=tmp + "/game.mkv")
    p = subprocess.Popen([tmp + "/hotcraft", "run", "-p", "build", "--", "build/game", "--auto"], cwd=game, env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    lines, started = [], threading.Event()
    def read():
        for l in p.stdout:
            if l.startswith("first frame"):
                started.at = time.time()
                started.set()
            else:
                lines.append((time.time(), l.rstrip()))
        started.set()
    threading.Thread(target=read, daemon=True).start()
    started.wait(60)
    if not hasattr(started, "at"):
        sys.exit("the game didn't start:\n" + "\n".join(l for _, l in lines))
    text = {n: open(f"{game}/{n}").read() for n in ("rules.cpp", "draw.cpp")}
    states = script(dict(text))
    for t, name, new, _, save in states:
        if save:
            time.sleep(max(0, started.at + t - time.time()))
            open(f"{game}/{name}", "w").write(new)
    if p.wait(SECONDS + 30) != 0:
        sys.exit("hotcraft failed:\n" + "\n".join(l for _, l in lines))
    return text, states, [(max(0, t - started.at), l) for t, l in lines]


def panes(t, text, states, lines):
    """What the editor and the terminal show at a time."""
    past = [s for s in states if s[0] <= t] or [states[0]]
    _, name, now, pos, _ = past[-1]
    saved = [s for s in past if s[4] and s[1] == name]
    row, col = now.count("\n", 0, pos), pos - (now.rfind("\n", 0, pos) + 1)
    # Scrolling follows the edit, not the caret.
    edit = [e for e in EDITS if e[1] == name and e[0] - 1.2 <= max(t, past[-1][0])] or [EDITS[0]]
    at = text[name].index(edit[-1][2][0][0])
    first = max(0, text[name].count("\n", 0, at) - 10)
    log = ["$ hotcraft run -p build -- build/game --auto"] + [l for at, l in lines if at <= t]
    return {"file": name, "dirty": now != (saved[-1][2] if saved else text[name]), "first": first + 1, "row": row - first, "col": col,
            "lines": now.split("\n")[first:first + ROWS], "log": log[-6:]}


def main():
    tmp = tempfile.mkdtemp(prefix="hotcraft-demo.")
    try:
        text, states, lines = record(tmp)
        print("\n".join(f"{t:5.1f}  {l}" for t, l in lines))
        shots, order = {}, []
        for i in range(FPS * SECONDS):
            s = json.dumps(panes(i / FPS, text, states, lines))
            order.append(hashlib.sha1(s.encode()).hexdigest()[:12])
            shots[order[-1]] = s
        keys, batch = list(shots), 16
        def shoot(i):
            some = keys[i:i + batch]
            url = f"file://{HERE}/frame.html#{urllib.parse.quote('[' + ','.join(shots[k] for k in some) + ']')}"
            subprocess.run([CHROME, "--headless=new", "--disable-gpu", "--hide-scrollbars", "--force-device-scale-factor=1", f"--user-data-dir={tmp}/chrome-{i}",
                            f"--window-size=1200,{560 * len(some)}", f"--screenshot={tmp}/{i}.png", url], check=True, capture_output=True)
            for n, k in enumerate(some):
                subprocess.run(["ffmpeg", "-v", "error", "-y", "-i", f"{tmp}/{i}.png", "-vf", f"crop=1200:560:0:{560 * n}", f"{tmp}/{k}.png"], check=True)
        with concurrent.futures.ThreadPoolExecutor(3) as pool:
            list(pool.map(shoot, range(0, len(keys), batch)))
        with open(tmp + "/list.txt", "w") as f:
            for key in order:
                f.write(f"file '{key}.png'\nduration {1 / FPS:.5f}\n")
        subprocess.run(["ffmpeg", "-v", "error", "-y", "-r", str(FPS), "-f", "concat", "-safe", "0", "-i", tmp + "/list.txt", "-i", tmp + "/game.mkv", "-filter_complex",
                        f"[1]scale=590:332:flags=lanczos[g];[0]fps={FPS}[p];[p][g]overlay=593:47:shortest=1,split[a][b];[a]palettegen=max_colors=256:stats_mode=full[c];[b][c]paletteuse=dither=bayer:bayer_scale=4:diff_mode=rectangle", OUT], check=True)
        print(f"{OUT}: {len(order)} frames, {len(shots)} drawn, {os.path.getsize(OUT) / 1e6:.1f} MB")
    finally:
        shutil.rmtree(tmp, ignore_errors=True)


main()
