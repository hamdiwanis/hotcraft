package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
)

// Doom has no console. The first edit gives it a debug log, as a developer
// would, and the edits after it are seen there.
var doom = &program{
	name: "doom", repo: "chocolate-doom/chocolate-doom", tag: "chocolate-doom-3.1.1", commit: "410d96855b5df5410ff591a90efeafa889119224",
	build: `[ -f build/build.ninja ] || cmake -S . -B build -G Ninja -DCMAKE_BUILD_TYPE=Debug -DCMAKE_EXPORT_COMPILE_COMMANDS=ON -DCMAKE_C_COMPILER="$CC"
cmake --build build -j$JOBS --target chocolate-doom`,
	db: "build", exe: "build/src/chocolate-doom",
	before: func(r *run) error {
		b, err := r.unzip("https://github.com/freedoom/freedoom/releases/download/v0.13.0/freedoom-0.13.0.zip", "3f9b264f3e3ce503b4fb7f6bdcb1f419d93c7b546f4df3e874dd878db9688f59", "freedoom-0.13.0/freedoom1.wad")
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(r.dir, "freedoom1.wad"), b, 0o644)
	},
	args: func(r *run) []string {
		return []string{"-iwad", "freedoom1.wad", "-window", "-nogui", "-config", "realworld.cfg", "-warp", "1", "1", "-skill", "4"}
	},
	env: []string{"SDL_VIDEODRIVER=dummy", "SDL_AUDIODRIVER=dummy"},
	state: func(r *run) error {
		b, err := os.ReadFile(r.trace)
		if err != nil {
			return err
		}
		tics := regexp.MustCompile(`(?m)^tic (\d+)`).FindAllSubmatch(b, -1)
		before := 0
		for _, t := range tics {
			n, _ := strconv.Atoi(string(t[1]))
			if n < before {
				return fmt.Errorf("the game's clock went from %d to %d", before, n)
			}
			before = n
		}
		return nil
	},
	edits: []edit{
		{
			name: "a debug log, called from another file", kind: added,
			file: "src/m_misc.h",
			old:  "void M_NormalizeSlashes(char *str);\n",
			new:  "void M_NormalizeSlashes(char *str);\nvoid M_Trace(const char *s, ...) PRINTF_ATTR(1, 2);\n",
			also: []change{
				{"src/m_misc.c", "void M_NormalizeSlashes(char *str)\n", `void M_Trace(const char *s, ...)
{
    static FILE *f;
    va_list args;

    if (f == NULL)
    {
        f = fopen(getenv("TRACE"), "a");
    }
    va_start(args, s);
    vfprintf(f, s, args);
    va_end(args);
    fputc('\n', f);
    fflush(f);
}

void M_NormalizeSlashes(char *str)
`},
				{"src/doom/p_tick.c", "#include \"p_local.h\"\n", "#include \"p_local.h\"\n#include \"m_misc.h\"\n"},
				{"src/doom/p_tick.c", "    leveltime++;	\n", `    leveltime++;	
    if (leveltime % 10 == 0)
	M_Trace("tic %d health %d ammo %d viewheight %d", gametic, players[0].health, players[0].ammo[0], players[0].viewheight >> FRACBITS);
`},
			},
			probe: "trace", want: `(?m)^tic \d+ health 100 ammo 50 viewheight 41$`,
		},
		{
			name: "the player fires by himself", kind: body,
			file:  "src/doom/p_user.c",
			old:   "    // chain saw run forward\n    cmd = &player->cmd;\n",
			new:   "    // chain saw run forward\n    cmd = &player->cmd;\n    cmd->buttons |= BT_ATTACK;\n",
			probe: "trace", want: `(?m)^tic .* ammo [1-4]?\d `,
		},
		{
			name: "ammunition never ends", kind: static,
			file:  "src/doom/p_pspr.c",
			old:   "        player->ammo[ammonum] -= amount;",
			new:   "        player->ammo[ammonum] = 150 - amount;",
			probe: "trace", want: `(?m)^tic .* ammo 149 `,
		},
		{
			name: "the player's height, in a header", kind: macro,
			file:  "src/doom/p_local.h",
			old:   "#define VIEWHEIGHT		(41*FRACUNIT)",
			new:   "#define VIEWHEIGHT		(30*FRACUNIT)",
			probe: "trace", want: `(?m)^tic .* viewheight 30$`,
		},
		{
			name: "the menu's skull blinks faster", kind: body,
			file:  "src/doom/m_menu.c",
			old:   "	whichSkull ^= 1;\n	skullAnimCounter = 8;\n",
			new:   "	whichSkull ^= 1;\n	skullAnimCounter = 4;\n	M_Trace(\"skull %d next in %d\", whichSkull, skullAnimCounter);\n",
			probe: "trace", want: `(?m)^skull [01] next in 4$`,
		},
		{
			name: "which sound channel is taken", kind: static,
			file:  "src/doom/s_sound.c",
			old:   "    // None available\n    if (cnum == snd_channels)\n    {\n        // Look",
			new:   "    M_Trace(\"%s on channel %d of %d\", sfxinfo->name, cnum, snd_channels);\n\n    // None available\n    if (cnum == snd_channels)\n    {\n        // Look",
			probe: "trace", want: `(?m)^pistol on channel \d of 8$`,
		},
		{
			name: "a case of the main drawing function", kind: switches,
			file:  "src/doom/d_main.c",
			old:   "      case GS_LEVEL:\n	if (!gametic)\n	    break;\n",
			new:   "      case GS_LEVEL:\n	if (!gametic)\n	    break;\n	if (gametic % 35 == 0)\n	    M_Trace(\"drawing a level, wipe %d\", wipe);\n",
			probe: "trace", want: `(?m)^drawing a level, wipe 0$`,
		},
		{
			name: "a random number function", kind: body,
			file:  "src/doom/m_random.c",
			old:   "    rndindex = (rndindex+1)&0xff;\n",
			new:   "    rndindex = (rndindex+1)&0xff;\n    if (rndindex % 16 == 0)\n	M_Trace(\"random %d first %d\", rndindex, rndtable[0]);\n",
			also:  []change{{"src/doom/m_random.c", "static const unsigned char rndtable", "#include \"m_misc.h\"\n\nstatic const unsigned char rndtable"}},
			probe: "trace", want: `(?m)^random \d+ first 0$`,
		},
		{
			name: "the table of random numbers", kind: table,
			file:  "src/doom/m_random.c",
			old:   "    0,   8, 109, 220,",
			new:   "    7,   8, 109, 220,",
			probe: "trace", want: `(?m)^random \d+ first 7$`,
		},
		{
			name: "a counter of shots", kind: variable,
			file:  "src/doom/p_pspr.c",
			old:   "    S_StartSound (player->mo, sfx_pistol);\n\n    P_SetMobjState (player->mo, S_PLAY_ATK2);\n",
			new:   "    static int shots;\n\n    M_Trace(\"shot %d\", ++shots);\n    S_StartSound (player->mo, sfx_pistol);\n\n    P_SetMobjState (player->mo, S_PLAY_ATK2);\n",
			also:  []change{{"src/doom/p_pspr.c", "#include \"m_random.h\"\n", "#include \"m_misc.h\"\n#include \"m_random.h\"\n"}},
			probe: "trace", want: `(?m)^shot [2-9]$`,
		},
		{
			name: "the counter's text; the count goes on", kind: text,
			file:  "src/doom/p_pspr.c",
			old:   `M_Trace("shot %d", ++shots);`,
			new:   `M_Trace("bullet %d", ++shots);`,
			probe: "trace", want: `(?m)^bullet ([3-9]|\d\d+)$`,
		},
		{
			name: "a field in the player struct", kind: layout,
			file:  "src/doom/d_player.h",
			old:   "    int			cheats;		\n",
			new:   "    int			cheats;		\n    int			combo;\n",
			also:  []change{{"src/doom/p_tick.c", "    leveltime++;	\n", "    leveltime++;	\n    if (leveltime % 10 == 0)\n	M_Trace(\"combo %d\", players[0].combo++);\n"}},
			probe: "trace", want: `(?m)^combo`,
		},
		{
			name: "one more parameter", kind: body,
			file: "src/doom/p_pspr.c",
			old:  "( mobj_t*	mo,\n  boolean	accurate )\n",
			new:  "( mobj_t*	mo,\n  boolean	accurate,\n  int		bonus )\n",
			also: []change{
				{"src/doom/p_pspr.c", "    damage = 5*(P_Random ()%3+1);\n", "    damage = 5*(P_Random ()%3+1) + bonus;\n    M_Trace(\"damage %d\", damage);\n"},
				{"src/doom/p_pspr.c", "    P_GunShot (player->mo, !player->refire);\n}\n\n\n//\n// A_FireShotgun\n", "    P_GunShot (player->mo, !player->refire, 100);\n}\n\n\n//\n// A_FireShotgun\n"},
				{"src/doom/p_pspr.c", "	P_GunShot (player->mo, false);\n", "	P_GunShot (player->mo, false, 0);\n"},
				{"src/doom/p_pspr.c", "    P_GunShot (player->mo, !player->refire);\n}\n\n\n\n//", "    P_GunShot (player->mo, !player->refire, 0);\n}\n\n\n\n//"},
			},
			probe: "trace", want: `(?m)^damage 1(05|10|15)$`,
		},
		{
			name: "puffs of smoke rise faster", kind: body,
			file:  "src/doom/p_mobj.c",
			old:   "    th = P_SpawnMobj (x,y,z, MT_PUFF);\n    th->momz = FRACUNIT;\n",
			new:   "    th = P_SpawnMobj (x,y,z, MT_PUFF);\n    th->momz = 3*FRACUNIT;\n    M_Trace(\"puff rises by %d\", th->momz >> FRACBITS);\n",
			also:  []change{{"src/doom/p_mobj.c", "#include \"m_random.h\"\n", "#include \"m_misc.h\"\n#include \"m_random.h\"\n"}},
			probe: "trace", want: `(?m)^puff rises by 3$`,
		},
		{
			name: "a callback for each line a shot crosses", kind: body,
			file:  "src/doom/p_map.c",
			old:   "	if (li->special)\n	    P_ShootSpecialLine (shootthing, li);\n",
			new:   "	M_Trace(\"crosses line %d\", (int) (li - lines));\n	if (li->special)\n	    P_ShootSpecialLine (shootthing, li);\n",
			probe: "trace", want: `(?m)^crosses line \d+$`,
		},
		{
			name: "a pixel of each frame, in a file that all games share", kind: body,
			file:  "src/i_video.c",
			old:   "    // Draw disk icon before blit, if necessary.\n",
			new:   "    M_Trace(\"pixel %d\", I_VideoBuffer[60 * SCREENWIDTH + 40]);\n\n    // Draw disk icon before blit, if necessary.\n",
			probe: "trace", want: `(?m)^pixel \d+$`,
		},
		{
			name: "walls in one colour, in the innermost loop", kind: body,
			file:  "src/doom/r_draw.c",
			old:   "	//  using a lighting/special effects LUT.\n	*dest = dc_colormap[dc_source[(frac>>FRACBITS)&127]];\n	\n	dest += SCREENWIDTH; \n	frac += fracstep;\n	\n    } while (count--); \n} \n\n\n\n// UNUSED.\n",
			new:   "	//  using a lighting/special effects LUT.\n	*dest = 253;\n	\n	dest += SCREENWIDTH; \n	frac += fracstep;\n	\n    } while (count--); \n} \n\n\n\n// UNUSED.\n",
			probe: "trace", want: `(?m)^pixel 253$`,
		},
		{
			name: "a function with static variables", kind: body,
			file:  "src/doom/st_stuff.c",
			old:   "    return lastcalc;\n",
			new:   "    M_Trace(\"face for health %d: %d\", oldhealth, lastcalc);\n    return lastcalc;\n",
			probe: "trace", want: `(?m)^face for health \d+: \d+$`,
		},
		{
			name: "a table that isn't const", kind: initial,
			file:  "src/doom/p_inter.c",
			old:   "int	clipammo[NUMAMMO] = {10, 4, 20, 1};",
			new:   "int	clipammo[NUMAMMO] = {99, 4, 20, 1};",
			also:  []change{{"src/doom/p_tick.c", `M_Trace("tic %d health %d`, `M_Trace("tic %d clip %d health %d`}, {"src/doom/p_tick.c", "gametic, players[0].health,", "gametic, clipammo[0], players[0].health,"}, {"src/doom/p_tick.c", "#include \"m_misc.h\"\n", "#include \"m_misc.h\"\nextern int clipammo[NUMAMMO];\n"}},
			probe: "trace", want: `(?m)^tic \d+ clip 99`,
		},
		{
			name: "the main loop", kind: loop,
			file:  "src/doom/d_main.c",
			old:   "    while (1)\n    {\n        D_RunFrame();\n",
			new:   "    while (1)\n    {\n        M_Trace(\"frame\");\n        D_RunFrame();\n",
			probe: "trace", want: `(?m)^frame$`,
		},
	},
}
