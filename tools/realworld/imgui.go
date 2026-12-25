package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

//go:embed imgui/host.cpp
var imguiHost []byte

// Dear ImGui is a library. imgui/host.cpp runs it without a screen, and
// returns the text and the shapes that it draws.
var imgui = &program{
	name: "imgui", repo: "ocornut/imgui", tag: "v1.93.1", commit: "1ddd7ee13d12cf2663ca175141e38398fab39711",
	before: func(r *run) error {
		path := filepath.Join(r.dir, "host.cpp")
		if b, err := os.ReadFile(path); err == nil && bytes.Equal(b, imguiHost) {
			return nil
		}
		return os.WriteFile(path, imguiHost, 0o644)
	},
	build: `mkdir -p o
for f in imgui imgui_draw imgui_tables imgui_widgets imgui_demo host; do
	[ o/$f.o -nt $f.cpp ] && [ -z "$(find . -maxdepth 1 -name '*.h' -newer o/$f.o)" ] || $CXX -g -O0 -I. -c $f.cpp -o o/$f.o || exit 1
done
$CXX -g -o host o/*.o`,
	recorded: true,
	exe:      "host",
	args:     func(r *run) []string { return nil },
	setup:    func(r *run) error { _, err := r.imgui("move"); return err },
	probe:    (*run).imgui,
	state: func(r *run) error {
		got, err := r.imgui("kept")
		if err == nil && got != "123 45" {
			err = fmt.Errorf("the window is at %q", got)
		}
		return err
	},
	edits: []edit{
		{
			name: "the mark in a checkbox", kind: body,
			file:  "imgui_widgets.cpp",
			old:   `mixed_value ? "[~]" : *v ? "[x]" : "[ ]"`,
			new:   `mixed_value ? "[~]" : *v ? "[on]" : "[off]"`,
			probe: "text", was: "[x] check", want: `\[on\] check`,
		},
		{
			name: "the text on a progress bar", kind: text,
			file:  "imgui_widgets.cpp",
			old:   `"%.0f%%", fraction * 100 + 0.01f`,
			new:   `"%.0f percent", fraction * 100 + 0.01f`,
			probe: "text", was: "100%", want: `(?m)^100 percent$`,
		},
		{
			name: "the name of a colour", kind: switches,
			file:  "imgui.cpp",
			old:   `case ImGuiCol_Text: return "Text";`,
			new:   `case ImGuiCol_Text: return "Ink";`,
			probe: "names", was: "Text", want: ` Ink `,
		},
		{
			name: "the name of a key", kind: table,
			file:  "imgui.cpp",
			old:   `    "Tab", "LeftArrow",`,
			new:   `    "Tabulator", "LeftArrow",`,
			probe: "names", was: "Tab", want: ` Tabulator$`,
		},
		{
			name: "the version, in the main header", kind: macro,
			file:  "imgui.h",
			old:   `#define IMGUI_VERSION       "1.93.1"`,
			new:   `#define IMGUI_VERSION       "1.93.1-live"`,
			probe: "names", was: "1.93.1 ", want: `^1\.93\.1-live `,
		},
		{
			name: "how whole numbers are shown", kind: table,
			file:  "imgui_widgets.cpp",
			old:   `"S32",  "%d",   "%d"    },`,
			new:   `"S32",  "<%d>", "%d"    },`,
			probe: "text", was: "{ 7 } scalar", want: `\{ <7> \} scalar`,
		},
		{
			name: "an inline function of the header", kind: header,
			file:  "imgui_internal.h",
			old:   "return (f < 0.0f) ? 0.0f : (f > 1.0f) ? 1.0f : f; }",
			new:   "return (f < 0.0f) ? 0.0f : (f > 1.0f) ? 0.5f : f; }",
			probe: "text", was: "100 percent", want: `(?m)^50 percent$`,
		},
		{
			name: "a slider that runs backwards, in a template", kind: body,
			file:  "imgui_widgets.cpp",
			old:   "            result = ImLerp(v_min, v_max, t);",
			new:   "            result = ImLerp(v_min, v_max, 1.0f - t);",
			probe: "click slider\ntext", was: "{ 73.684 } slider", want: `\{ 26\.316 \} slider`,
		},
		{
			name: "the line of a heading", kind: body,
			file:  "imgui_widgets.cpp",
			old:   `LogSetNextTextDecoration("---", NULL);`,
			new:   `LogSetNextTextDecoration("===", NULL);`,
			probe: "text", was: "--- Things", want: `=== Things`,
		},
		{
			name: "bullets get numbers", kind: variable,
			file:  "imgui_widgets.cpp",
			old:   "    RenderBullet(window->DrawList, bb.Min + ImVec2(style.FramePadding.x + g.FontSize * 0.5f, g.FontSize * 0.5f), text_col);\n    RenderText(bb.Min + ImVec2(g.FontSize + style.FramePadding.x * 2, 0.0f), text_begin, text_end, false);",
			new:   "    RenderBullet(window->DrawList, bb.Min + ImVec2(style.FramePadding.x + g.FontSize * 0.5f, g.FontSize * 0.5f), text_col);\n    static int bullets = 0;\n    LogText(\"#%d \", ++bullets);\n    RenderText(bb.Min + ImVec2(g.FontSize + style.FramePadding.x * 2, 0.0f), text_begin, text_end, false);",
			probe: "text", was: "a bullet", want: `#\d+ `,
		},
		{
			name: "the numbers' text; the count goes on", kind: text,
			file:  "imgui_widgets.cpp",
			old:   `LogText("#%d ", ++bullets);`,
			new:   `LogText("no. %d ", ++bullets);`,
			probe: "text", was: "#", want: `no\. ([2-9]|\d\d+) `,
		},
		{
			name: "a static function of the demo", kind: static,
			file:  "imgui_demo.cpp",
			old:   `ImGui::Text("Bullet point 3 (two calls)");`,
			new:   `ImGui::Text("Bullet point %d, edited", 1 + 2);`,
			probe: "demo", was: "Bullet point 3 (two calls)", want: `Bullet point 3, edited`,
		},
		{
			name: "what a text field accepts", kind: static,
			file:  "imgui_widgets.cpp",
			old:   "    unsigned int c = *p_char;\n    ImGuiInputTextFlags flags = state->Flags;",
			new:   "    if (*p_char == 'e')\n        *p_char = '3';\n    unsigned int c = *p_char;\n    ImGuiInputTextFlags flags = state->Flags;",
			probe: "click input\ntype eel\ntext", was: "eel", want: `33l`,
		},
		{
			name: "a new function for the mark", kind: added,
			file:  "imgui_widgets.cpp",
			old:   `mixed_value ? "[~]" : *v ? "[on]" : "[off]"`,
			new:   `mixed_value ? "[~]" : CheckMark(*v)`,
			also:  []change{{"imgui_widgets.cpp", "bool ImGui::Checkbox(const char* label, bool* v)\n", "static const char* CheckMark(bool v)\n{\n    return v ? \"[yes]\" : \"[no]\";\n}\n\nbool ImGui::Checkbox(const char* label, bool* v)\n"}},
			probe: "text", was: "[on] check", want: `\[yes\] check`,
		},
		{
			name: "a new function in another file", kind: header,
			file: "imgui.h",
			old:  "    IMGUI_API const char*   GetVersion();",
			new:  "    IMGUI_API int           GetWindowCount();\n    IMGUI_API const char*   GetVersion();",
			also: []change{
				{"imgui.cpp", "const char* ImGui::GetVersion()\n", "int ImGui::GetWindowCount()\n{\n    return GImGui->Windows.Size;\n}\n\nconst char* ImGui::GetVersion()\n"},
				{"imgui_demo.cpp", `ImGui::Text("dear imgui says hello! (%s) (%d)", IMGUI_VERSION, IMGUI_VERSION_NUM);`, `ImGui::Text("dear imgui has %d windows", ImGui::GetWindowCount());`},
			},
			probe: "demo", was: "says hello", want: `dear imgui has \d+ windows`,
		},
		{
			name: "a field in the window struct", kind: layout,
			file:  "imgui_internal.h",
			old:   "    ImGuiID                 MoveId;                             // == window->GetID(\"#MOVE\")\n",
			new:   "    int                     Bars;\n    ImGuiID                 MoveId;                             // == window->GetID(\"#MOVE\")\n",
			also:  []change{{"imgui_widgets.cpp", `"%.0f percent", fraction * 100 + 0.01f`, `"bar %d", window->Bars++`}},
			probe: "text", was: "50 percent", want: `(?m)^bar \d+$`,
		},
		{
			name: "a colour of the theme, set at the start", kind: startup,
			file:  "imgui_draw.cpp",
			old:   "    colors[ImGuiCol_WindowBg]               = ImVec4(0.15f, 0.15f, 0.15f, 1.00f);",
			new:   "    colors[ImGuiCol_WindowBg]               = ImVec4(0.25f, 0.15f, 0.15f, 1.00f);",
			probe: "paper", was: "0.15", want: `^0\.25$`,
		},
		{
			name: "the first value of a static", kind: initial,
			file:  "imgui_demo.cpp",
			old:   "        static bool check = true;\n        ImGui::Checkbox(\"checkbox\", &check);",
			new:   "        static bool check = false;\n        ImGui::Checkbox(\"checkbox\", &check);",
			probe: "demo", was: "[yes] checkbox", want: `\[no\] checkbox`,
		},
		{
			name: "every filled shape in red", kind: body,
			file:  "imgui_draw.cpp",
			old:   "    float width = p_max.x - p_min.x;\n    float height = p_max.y - p_min.y;\n    const float min_dim = ImMin(width, height);\n    flags |= Flags;\n",
			new:   "    float width = p_max.x - p_min.x;\n    float height = p_max.y - p_min.y;\n    const float min_dim = ImMin(width, height);\n    flags |= Flags;\n    col = IM_COL32(255, 0, 0, 255);\n",
			probe: "red", was: "0 red", want: `^[1-9]\d* red$`,
		},
		{
			name: "the program's main loop", kind: loop,
			file:  "host.cpp",
			old:   "  for (;;) {\n    frame();\n",
			new:   "  for (;;) {\n    frame();\n    puts(\"tick\");\n",
			probe: "output", want: `tick`,
		},
	},
}

func (r *run) imgui(line string) (string, error) {
	got, err := r.talk(line+"\n@@@\n", "@@@\n")
	return strings.TrimSpace(got), err
}
