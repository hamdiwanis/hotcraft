package main

import (
	"fmt"
	"strings"
	"time"
)

const tmuxClient = `T='./tmux -S tmux.sock -f /dev/null'; `

var tmux = &program{
	name: "tmux", repo: "tmux/tmux", tag: "3.8a", commit: "f07aba2f99e150d262f28844c2ccd6a8a34fb809",
	build: `[ -f configure ] || sh autogen.sh
[ -f Makefile ] || ./configure CC="$CC" CFLAGS="-g -O0" $([ "$(uname)" != Darwin ] || echo --disable-utf8proc --disable-jemalloc)
make -j$JOBS CC="$CC" tmux`,
	recorded: true,
	exe:      "tmux",
	args:     func(r *run) []string { return []string{"-S", "tmux.sock", "-f", "/dev/null", "-D"} },
	setup: func(r *run) error {
		if !poll(10*time.Second, func() bool { _, err := r.ask("sh", "-c", tmuxClient+"$T show -g"); return err == nil }) {
			return fmt.Errorf("it doesn't answer")
		}
		if _, err := r.tmux("$T new-session -d -s kept -x 100 -y 30 'sleep 100000'"); err != nil {
			return err
		}
		var err error
		r.notes["pane"], err = r.tmux(tmuxState)
		return err
	},
	probe: (*run).tmux,
	state: func(r *run) error {
		got, err := r.tmux(tmuxState)
		if err == nil && (got != r.notes["pane"] || !strings.HasPrefix(got, "$")) {
			err = fmt.Errorf("the session was %q and is %q", r.notes["pane"], got)
		}
		return err
	},
	edits: []edit{
		{
			name: "the text of list-sessions", kind: text,
			file:  "cmd-list-sessions.c",
			old:   `"#{session_name}: #{session_windows} windows "`,
			new:   `"#{session_name} has #{session_windows} windows "`,
			probe: "$T ls", was: "kept: 1 windows", want: `^kept has 1 windows`,
		},
		{
			name: "show-environment in words", kind: static,
			file:  "cmd-show-environment.c",
			old:   `cmdq_print(item, "%s=%s", envent->name, envent->value);`,
			new:   `cmdq_print(item, "%s is %s", envent->name, envent->value);`,
			probe: "$T setenv -g COLOR blue; $T showenv -g COLOR", was: "COLOR=blue", want: `^COLOR is blue$`,
		},
		{
			name: "the name of a colour", kind: switches,
			file:  "colour.c",
			old:   "	case 8:\n		return (\"default\");",
			new:   "	case 8:\n		return (\"whatever\");",
			probe: "$T display -p -t kept '#{pane_bg}'", was: "default", want: `^whatever$`,
		},
		{
			name: "an error message", kind: text,
			file:  "cmd-find.c",
			old:   `"can't find session: %s"`,
			new:   `"no session is called %s"`,
			probe: "$T has-session -t nothere", was: "can't find session", want: `no session is called nothere`,
		},
		{
			name: "the mark of the current window", kind: body,
			file:  "window.c",
			old:   "	if (wl == s->curw)\n		flags[pos++] = '*';",
			new:   "	if (wl == s->curw)\n		flags[pos++] = '@';",
			probe: "$T display -p -t kept '#{window_flags}'", was: "*", want: `^@$`,
		},
		{
			name: "a limit in the main header", kind: macro,
			file:  "tmux.h",
			old:   "#define WINDOW_MAXIMUM 10000",
			new:   "#define WINDOW_MAXIMUM 300",
			probe: "$T resize-window -t kept -x 2000 -y 30; $T display -p -t kept '#{window_width}'", was: "2000", want: `too large`,
		},
		{
			name: "a layout gets another name", kind: table,
			file:  "layout-set.c",
			old:   `{ "tiled", layout_set_tiled },`,
			new:   `{ "grid", layout_set_tiled },`,
			probe: "$T select-layout -t kept grid && echo done", was: "layout", want: `^done$`,
		},
		{
			name: "a command gets another alias", kind: table,
			file:  "cmd-rename-window.c",
			old:   `.alias = "renamew",`,
			new:   `.alias = "rnw",`,
			probe: "$T rnw -t kept hello; $T display -p -t kept '#{window_name}'", was: "unknown command", want: `^hello$`,
		},
		{
			name: "a comparison called by qsort", kind: static,
			file:  "sort.c",
			old:   "		result = sort_number_cmp(sa->id, sb->id);",
			new:   "		result = sort_number_cmp(sb->id, sa->id);",
			probe: "$T new-session -d -s other 'sleep 100000' 2>/dev/null; $T ls -O index -F '#{session_id}'", was: "$0\n$1", want: `^\$1\n\$0$`,
		},
		{
			name: "every character that a pane prints", kind: static,
			file:  "input.c",
			old:   "	utf8_set(&ictx->cell.cell.data, ictx->ch);",
			new:   "	utf8_set(&ictx->cell.cell.data, ictx->ch == 'x' ? 'X' : ictx->ch);",
			probe: "$T kill-window -t kept:7 2>/dev/null; $T new-window -d -t kept:7 'echo maximum; sleep 1000'; sleep 0.3; $T capture-pane -p -t kept:7", was: "maximum", want: `^maXimum`,
		},
		{
			name: "the version counts who asks", kind: variable,
			file:  "format.c",
			old:   "	return (xstrdup(getversion()));",
			new:   "	static u_int	asked;\n\n	return (format_printf(\"%s, asked %u times\", getversion(), ++asked));",
			probe: "$T display -p '#{version}'", was: "3.8a", want: `asked \d+ times$`,
		},
		{
			name: "the counter's text; the count goes on", kind: static,
			file:  "format.c",
			old:   `"%s, asked %u times"`,
			new:   `"%s, wanted %u times"`,
			probe: "$T display -p '#{version}'", was: "asked", want: `wanted ([2-9]|\d\d+) times$`,
		},
		{
			name: "a new function for words after numbers", kind: added,
			file:  "format.c",
			old:   "		return (format_printf(\"%u\", winlink_count(&ft->s->windows)));\n",
			new:   "		return (format_count(winlink_count(&ft->s->windows), \"window\"));\n",
			also:  []change{{"format.c", "/* Callback for session_windows. */\n", "static char *\nformat_count(u_int n, const char *what)\n{\n	return (format_printf(\"%u %s%s\", n, what, n == 1 ? \"\" : \"s\"));\n}\n\n/* Callback for session_windows. */\n"}},
			probe: "$T display -p -t other '#{session_windows}'", was: "1", want: `^1 window$`,
		},
		{
			name: "a new function in another file", kind: header,
			file: "tmux.h",
			old:  "u_int		 window_count_panes(struct window *, int);\n",
			new:  "u_int		 window_count_panes(struct window *, int);\nu_int		 window_area(struct window *);\n",
			also: []change{
				{"window.c", "u_int\nwindow_count_panes(struct window *w, int with_floating)\n", "u_int\nwindow_area(struct window *w)\n{\n	return (w->sx * w->sy);\n}\n\nu_int\nwindow_count_panes(struct window *w, int with_floating)\n"},
				{"format.c", "		return (format_printf(\"%u\", ft->w->sx));\n", "		return (format_printf(\"%u of %u\", ft->w->sx, window_area(ft->w)));\n"},
			},
			probe: "$T display -p -t other '#{window_width}'", was: "80", want: `^80 of 1920$`,
		},
		{
			name: "a field in the session struct", kind: layout,
			file:  "tmux.h",
			old:   "	struct timeval	 creation_time;\n	struct timeval	 last_attached_time;\n	struct timeval	 activity_time;\n	struct timeval	 last_activity_time;\n",
			new:   "	struct timeval	 creation_time;\n	u_int		 asked;\n	struct timeval	 last_attached_time;\n	struct timeval	 activity_time;\n	struct timeval	 last_activity_time;\n",
			also:  []change{{"format.c", "format_count(winlink_count(&ft->s->windows), \"window\")", "format_count(ft->s->asked++, \"question\")"}},
			probe: "$T display -p -t other '#{session_windows}'", was: "1 window", want: `question`,
		},
		{
			name: "the default of an option", kind: startup,
			file:  "options-table.c",
			old:   "	  .default_num = 10,\n	  .unit = \"milliseconds\",",
			new:   "	  .default_num = 20,\n	  .unit = \"milliseconds\",",
			probe: "$T show -sv escape-time", was: "10", want: `^20$`,
		},
		{
			name: "how flags are shown", kind: switches,
			file:  "options.c",
			old:   `s = xstrdup(ov->number ? "on" : "off");`,
			new:   `s = xstrdup(ov->number ? "yes" : "no");`,
			probe: "$T show -gv set-titles", was: "off", want: `^no$`,
		},
		{
			name: "shorter samples of the clipboard", kind: body,
			file:  "paste.c",
			old:   "	const size_t	 width = 200;",
			new:   "	const size_t	 width = 20;",
			probe: "$T set-buffer -b long aaaaaaaaaabbbbbbbbbbcccccccccc; $T lsb -F '#{buffer_sample}'", was: "bccc", want: `^a{10}b{10}\.\.\.$`,
		},
		{
			name: "escaping one more character", kind: static,
			file:  "cmd-show-environment.c",
			old:   `if (c == '$' || c == '` + "`" + `' || c == '"' || c == '\\')`,
			new:   `if (c == '$' || c == '` + "`" + `' || c == '"' || c == '\\' || c == '!')`,
			probe: "$T setenv -g LOUD 'hey!'; $T showenv -gs LOUD", was: `"hey!"`, want: `^LOUD="hey\\!"`,
		},
		{
			name: "the server's main loop", kind: loop,
			file:  "proc.c",
			old:   "	do\n		event_loop(EVLOOP_ONCE);\n	while (",
			new:   "	do {\n		event_loop(EVLOOP_ONCE);\n		fclose(fopen(\"looped\", \"w\"));\n	} while (",
			probe: "rm -f looped; $T display -p -t kept x; sleep 0.1; ls | grep looped", was: "x", want: `^x\nlooped$`,
		},
	},
}

const tmuxState = "$T display -p -t kept '#{session_id} #{session_created} #{pane_pid}'"

func (r *run) tmux(line string) (string, error) {
	return r.ask("sh", "-c", tmuxClient+line+"; true")
}
