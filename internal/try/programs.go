// Package try fetches known programs and gets them ready to be edited while they run.
package try

type Program struct {
	Name  string
	About string

	source string // a git repository
	commit string // the full hash
	data   archive
	needs  []need

	options []string // for cmake
	target  string   // what to build
	path    string   // of the program, in the build folder
	args    []string // DATA stands for the folder with the data

	Edits []Edit
}

type archive struct {
	dir    string // where to put the files, inside the program's folder
	url    string
	size   int64
	sha256 string
	files  []string // the ones to take out of it
}

// Edit is a change that was tried and shows at once.
type Edit struct {
	File     string
	In       string // how the function with Old begins
	Old, New string
	Effect   string
}

type need struct {
	name     string
	header   string // empty for a command
	packages [4]string
}

// managers are in the order of need.packages.
var managers = [4]struct{ name, install string }{
	{"apt-get", "sudo apt-get install"},
	{"dnf", "sudo dnf install"},
	{"pacman", "sudo pacman -S"},
	{"brew", "brew install"},
}

var tools = []need{
	{"git", "", [4]string{"git", "git", "git", "git"}},
	{"cmake", "", [4]string{"cmake", "cmake", "cmake", "cmake"}},
	{"make", "", [4]string{"make", "make", "make", "make"}},
}

var Programs = []*Program{{
	Name:  "doom",
	About: "Chocolate Doom, with the free levels of Freedoom. Needs SDL2, and downloads about 30 MB",

	source: "https://github.com/chocolate-doom/chocolate-doom",
	commit: "410d96855b5df5410ff591a90efeafa889119224", // 3.1.1
	data: archive{
		dir:    "freedoom",
		url:    "https://github.com/freedoom/freedoom/releases/download/v0.13.0/freedoom-0.13.0.zip",
		size:   24143781,
		sha256: "3f9b264f3e3ce503b4fb7f6bdcb1f419d93c7b546f4df3e874dd878db9688f59",
		files:  []string{"freedoom-0.13.0/COPYING.txt", "freedoom-0.13.0/freedoom1.wad"},
	},
	needs: []need{
		{"SDL2", "SDL2/SDL.h", [4]string{"libsdl2-dev", "SDL2-devel", "sdl2", "sdl2"}},
		{"SDL2_mixer", "SDL2/SDL_mixer.h", [4]string{"libsdl2-mixer-dev", "SDL2_mixer-devel", "sdl2_mixer", "sdl2_mixer"}},
	},

	options: []string{"-DENABLE_SDL2_NET=OFF"},
	target:  "chocolate-doom",
	path:    "src/chocolate-doom",
	args:    []string{"-iwad", "DATA/freedoom1.wad", "-config", "DATA/default.cfg", "-extraconfig", "DATA/extra.cfg", "-window", "-nograbmouse", "-warp", "1", "1"},

	Edits: []Edit{
		{"src/doom/r_main.c", "void R_SetupFrame (", "extralight = player->extralight;", "extralight = player->extralight + 8;", "the lights go on"},
		{"src/doom/p_pspr.c", "A_FirePistol\n", "P_GunShot (player->mo, !player->refire);", "P_SpawnPlayerMissile (player->mo, MT_ROCKET);", "the pistol fires rockets: press Ctrl"},
		{"src/doom/p_user.c", "void P_MovePlayer (", "cmd->forwardmove*2048", "cmd->forwardmove*8192", "you run four times as fast: hold the up arrow"},
	},
}}
