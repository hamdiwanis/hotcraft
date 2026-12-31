package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const openttdConfig = `[game_creation]
map_x = 7
map_y = 7

[network]
server_name = realworld
server_port = 17380
server_admin_port = 17381
server_game_type = local
`

var openttd = &program{
	name: "openttd", repo: "OpenTTD/OpenTTD", tag: "16.0", commit: "c86acf0b05839aa7b973bef5f8591a60caa8a13a",
	before: func(r *run) error {
		if err := os.WriteFile(filepath.Join(r.dir, "realworld.cfg"), []byte(openttdConfig), 0o644); err != nil {
			return err
		}
		b, err := r.unzip("https://cdn.openttd.org/opengfx-releases/7.1/opengfx-7.1-all.zip", "928fcf34efd0719a3560cbab6821d71ce686b6315e8825360fba87a7a94d7846", "opengfx-7.1.tar")
		if err != nil {
			return err
		}
		dir := filepath.Join(r.dir, "build", "baseset")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, "opengfx-7.1.tar"), b, 0o644)
	},
	build: `[ -f build/build.ninja ] || cmake -S . -B build -G Ninja -DOPTION_DEDICATED=ON -DOPTION_USE_ASSERTS=ON -DCMAKE_BUILD_TYPE=Debug -DCMAKE_EXPORT_COMPILE_COMMANDS=ON -DCMAKE_C_COMPILER="$CC" -DCMAKE_CXX_COMPILER="$CXX"
cmake --build build -j$JOBS --target openttd`,
	db: "build", exe: "build/openttd",
	args: func(r *run) []string { return []string{"-D", "-c", filepath.Join(r.dir, "realworld.cfg")} },
	setup: func(r *run) error {
		if !poll(2*time.Minute, func() bool { return strings.Contains(r.out.from(0), "starting game") || r.over() }) {
			return errors.New("it makes no map")
		}
		got, err := r.openttd("getseed")
		r.notes["seed"] = seed.FindString(got)
		return err
	},
	probe: (*run).openttd,
	state: func(r *run) error {
		got, err := r.openttd("getseed\ngetdate")
		if err != nil {
			return err
		}
		day := regexp.MustCompile(`\d{4}-\d\d-\d\d`).FindString(got)
		if s := seed.FindString(got); s == "" || s != r.notes["seed"] {
			return fmt.Errorf("the game was %q and is %q", r.notes["seed"], got)
		}
		if day == "" || day < r.notes["day"] && r.notes["pid"] == fmt.Sprint(r.pid) {
			return fmt.Errorf("the date went from %s to %q", r.notes["day"], got)
		}
		r.notes["day"], r.notes["pid"] = day, fmt.Sprint(r.pid)
		return nil
	},
	edits: []edit{
		{
			name: "the text of getdate", kind: static,
			file:  "src/console_cmds.cpp",
			old:   `"Date: {:04d}-{:02d}-{:02d}"`,
			new:   `"Today is {:04d}-{:02d}-{:02d}"`,
			probe: "getdate", was: "Date: ", want: `^Today is \d{4}-`,
		},
		{
			name: "an error message", kind: text,
			file:  "src/console.cpp",
			old:   `"Command '{}' not found."`,
			new:   `"There is no command '{}'."`,
			probe: "nonsense", was: "not found", want: `There is no command 'nonsense'`,
		},
		{
			name: "how switches are shown, a virtual function", kind: body,
			file:  "src/settings.cpp",
			old:   `return val ? "true" : "false";`,
			new:   `return val ? "yes" : "no";`,
			probe: "setting economy.give_money", was: "'true'", want: `is 'yes'`,
		},
		{
			name: "a table of names in a function", kind: table,
			file:  "src/framerate_gui.cpp",
			old:   "		\"Game loop\",\n		\"  GL station ticks\",",
			new:   "		\"The whole game\",\n		\"  GL station ticks\",",
			probe: "fps", was: "Game loop times", want: `The whole game times`,
		},
		{
			name: "a constexpr table", kind: table,
			file:  "src/gamelog.cpp",
			old:   `	"new game started",`,
			new:   `	"a new world",`,
			probe: "gamelog", was: "new game started", want: `Tick \d+: a new world`,
		},
		{
			name: "every town, every tick", kind: body,
			file:  "src/town_cmd.cpp",
			old:   "	if (_game_mode == GameMode::Editor) return;\n\n	for (Town *t : Town::Iterate()) {\n		TownTickHandler(t);\n	}\n",
			new:   "	if (_game_mode == GameMode::Editor) return;\n\n	if (TimerGameTick::counter % 64 == 0) {\n		fmt::print(\"{} towns grow\\n\", Town::GetNumItems());\n		fflush(stdout);\n	}\n	for (Town *t : Town::Iterate()) {\n		TownTickHandler(t);\n	}\n",
			probe: "output", want: `\d+ towns grow`,
		},
		{
			name: "pwd counts its calls", kind: variable,
			file:  "src/console_cmds.cpp",
			old:   "	IConsolePrint(CC_DEFAULT, FiosGetCurrentPath());",
			new:   "	static int asked = 0;\n	IConsolePrint(CC_DEFAULT, \"{} (asked {} times)\", FiosGetCurrentPath(), ++asked);",
			probe: "pwd", want: `\(asked \d+ times\)`,
		},
		{
			name: "the counter's text; the count goes on", kind: text,
			file:  "src/console_cmds.cpp",
			old:   `"{} (asked {} times)"`,
			new:   `"{} (wanted {} times)"`,
			probe: "pwd", want: `\(wanted ([2-9]|\d\d+) times\)`,
		},
		{
			name: "a comma between a command and its argument", kind: switches,
			file:  "src/console.cpp",
			old:   "			case ' ': // Token separator\n",
			new:   "			case ',':\n			case ' ': // Token separator\n",
			probe: "echo,hello", was: "echo,hello", want: `^hello$`,
		},
		{
			name: "how deep an alias may go", kind: macro,
			file:  "src/console.cpp",
			old:   "static const uint ICON_MAX_RECURSE = 10; ",
			new:   "static const uint ICON_MAX_RECURSE = 3; ",
			probe: "alias loop \"echo turn; loop\"\nloop", was: "turn\nturn\nturn\nturn\n", want: `^(turn\n){3}Too many`,
		},
		{
			name: "a new function in another file", kind: header,
			file: "src/fios.h",
			old:  "std::string FiosGetCurrentPath();\n",
			new:  "std::string FiosGetCurrentPath();\nsize_t FiosGetPathLength();\n",
			also: []change{
				{"src/fios.cpp", "std::string FiosGetCurrentPath()\n{\n	return *_fios_path;\n}\n", "std::string FiosGetCurrentPath()\n{\n	return *_fios_path;\n}\n\nsize_t FiosGetPathLength()\n{\n	return _fios_path->size();\n}\n"},
				{"src/console_cmds.cpp", `"{} (wanted {} times)", FiosGetCurrentPath(), ++asked`, `"{} ({} letters)", FiosGetCurrentPath(), FiosGetPathLength() + ++asked * 0`},
			},
			probe: "pwd", was: "wanted", want: `\(\d+ letters\)`,
		},
		{
			name: "a new function for the seed", kind: added,
			file:  "src/console_cmds.cpp",
			old:   "	IConsolePrint(CC_DEFAULT, \"Generation Seed: {}\", _settings_game.game_creation.generation_seed);",
			new:   "	IConsolePrint(CC_DEFAULT, \"Generation Seed: {} or {}\", _settings_game.game_creation.generation_seed, InHex(_settings_game.game_creation.generation_seed));",
			also:  []change{{"src/console_cmds.cpp", "static bool ConGetSeed(std::span<std::string_view> argv)\n", "static std::string InHex(uint32_t n)\n{\n	return fmt::format(\"0x{:08X}\", n);\n}\n\nstatic bool ConGetSeed(std::span<std::string_view> argv)\n"}},
			probe: "getseed", want: `: \d+ or 0x[0-9A-F]{8}$`,
		},
		{
			name: "a lambda that a global timer calls", kind: static,
			file:  "src/engine.cpp",
			old:   "TimerGameCalendar::Priority::Engine}, [](auto)\n{\n	for (Company *c : Company::Iterate()) {\n		c->avail_railtypes",
			new:   "TimerGameCalendar::Priority::Engine}, [](auto)\n{\n	fmt::print(\"a new day for {} engines\\n\", Engine::GetNumItems());\n	fflush(stdout);\n	for (Company *c : Company::Iterate()) {\n		c->avail_railtypes",
			probe: "output", want: `a new day for \d+ engines`,
		},
		{
			name: "a lambda in a function", kind: body,
			file:  "src/gamelog.cpp",
			old:   "		IConsolePrint(CC_WARNING, s);",
			new:   "		IConsolePrint(CC_WARNING, \"| {}\", s);",
			probe: "gamelog", was: "---- gamelog start", want: `(?m)^\| ---- gamelog start`,
		},
		{
			name: "what the log says about a setting", kind: body,
			file:  "src/gamelog.cpp",
			old:   `"Setting changed: {} : {} -> {}"`,
			new:   `"{} was {}, is {}"`,
			probe: "setting vehicle.max_trains 77\nsetting vehicle.max_trains 500\nsetting construction.extra_dynamite 0\nsetting construction.extra_dynamite 1\ngamelog", want: ` was \d+, is \d+`,
		},
		{
			name: "the range of a setting", kind: text,
			file:  "src/settings.cpp",
			old:   `"Current value for '{}' is '{}' (min: {}{}, max: {}, def: {})."`,
			new:   `"{} is '{}' (from {}{} to {}, usually {})."`,
			probe: "setting vehicle.max_trains", was: "min: 0", want: `from 0 to \d+, usually \d+`,
		},
		{
			name: "a field in the command struct", kind: layout,
			file:  "src/console_internal.h",
			old:   "	IConsoleCmdProc *proc;    ///< process executed when command is typed\n",
			new:   "	uint32_t used = 0;\n	IConsoleCmdProc *proc;    ///< process executed when command is typed\n",
			also:  []change{{"src/console.cpp", "				if (!cmd->proc(views)) { // index started with 0\n", "				if (cmd->name == \"pwd\") IConsolePrint(CC_DEFAULT, \"used {} times\", ++cmd->used);\n				if (!cmd->proc(views)) { // index started with 0\n"}},
			probe: "pwd", want: `^used \d+ times`,
		},
		{
			name: "a new command, registered at the start", kind: startup,
			file:  "src/console_cmds.cpp",
			old:   "	IConsole::CmdRegister(\"echo\",                    ConEcho);\n",
			new:   "	IConsole::CmdRegister(\"echo\",                    ConEcho);\n	IConsole::CmdRegister(\"shout\",                   ConEcho);\n",
			probe: "shout hello", was: "no command", want: `^hello$`,
		},
		{
			name: "list_cmds marks its lines", kind: static,
			file:  "src/console_cmds.cpp",
			old:   "ConsoleHookResult::Hide) IConsolePrint(CC_DEFAULT, cmd->name);",
			new:   "ConsoleHookResult::Hide) IConsolePrint(CC_DEFAULT, \"* {}\", cmd->name);",
			probe: "list_cmds getse", was: "getseed", want: `^\* getseed$`,
		},
		{
			name: "the server's main loop", kind: loop,
			file:  "src/video/dedicated_v.cpp",
			old:   "		this->Tick();\n		this->SleepTillNextTick();\n",
			new:   "		this->Tick();\n		fmt::print(\"a tick\\n\");\n		fflush(stdout);\n		this->SleepTillNextTick();\n",
			probe: "output", want: `a tick`,
		},
	},
}

var seed = regexp.MustCompile(`Generation Seed: \d+`)
var printed = regexp.MustCompile(`(?m)^\[\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\] ?`)

// openttd runs console commands. The server reads all lines that are there, but
// carries out only one, and the next when more input comes.
func (r *run) openttd(commands string) (string, error) {
	answered := make(chan struct{})
	defer close(answered)
	go func() {
		for {
			select {
			case <-answered:
				return
			case <-time.After(60 * time.Millisecond):
				fmt.Fprintln(r.in, "#")
			}
		}
	}()
	got, err := r.talk(commands+"\necho @@@\n", "@@@\n")
	return strings.TrimSpace(printed.ReplaceAllString(got, "")), err
}
