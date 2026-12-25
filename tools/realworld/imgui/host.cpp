#include "imgui.h"
#include <map>
#include <poll.h>
#include <stdio.h>
#include <string>
#include <unistd.h>

static std::string copied;
static std::map<std::string, ImVec2> centers;
static ImVec2 place;

static void remember(const char *name) {
  ImVec2 a = ImGui::GetItemRectMin(), b = ImGui::GetItemRectMax();
  centers[name] = ImVec2((a.x + b.x) / 2, (a.y + b.y) / 2);
}

static void window() {
  static bool checked = true;
  static int clicks = 0, scalar = 7;
  static float slider = 0;
  static char text[64] = "";
  const int low = 0, high = 10;
  ImGui::Begin("Widgets");
  ImGui::SeparatorText("Things");
  ImGui::Checkbox("check", &checked);
  remember("check");
  if (ImGui::Button("click"))
    clicks++;
  remember("button");
  ImGui::SameLine();
  ImGui::Text("clicked %d times", clicks);
  ImGui::SliderFloat("slider", &slider, 0, 100);
  remember("slider");
  ImGui::SliderScalar("scalar", ImGuiDataType_S32, &scalar, &low, &high);
  ImGui::InputText("input", text, sizeof text);
  remember("input");
  ImGui::BulletText("a bullet");
  ImGui::ProgressBar(1.5f);
  ImGui::End();
}

static void frame() {
  ImGui::GetIO().DeltaTime = 1 / 60.0f;
  ImGui::NewFrame();
  ImGui::Begin("Kept");
  place = ImGui::GetWindowPos();
  ImGui::End();
  window();
  ImGui::ShowDemoWindow();
  ImGui::Begin("Dear ImGui Demo");
  ImGui::GetStateStorage()->SetInt(ImGui::GetID("Widgets"), 1);
  ImGui::End();
  ImGui::Render();
}

static void command(const std::string &line) {
  ImGuiIO &io = ImGui::GetIO();
  std::string word = line.substr(0, line.find(' ')), rest = line.substr(std::min(line.size(), word.size() + 1));
  if (word == "text" || word == "demo") {
    ImGui::NewFrame();
    ImGui::LogToClipboard(9);
    word == "text" ? window() : ImGui::ShowDemoWindow();
    ImGui::LogFinish();
    ImGui::Render();
    printf("%s\n", copied.c_str());
  } else if (word == "click") {
    frame();
    io.AddMousePosEvent(centers[rest].x, centers[rest].y);
    frame();
    for (bool down : {true, false}) {
      io.AddMouseButtonEvent(0, down);
      frame();
      frame();
    }
  } else if (word == "type") {
    io.AddInputCharactersUTF8(rest.c_str());
    for (int i = 0; i < 3; i++)
      frame();
  } else if (word == "names") {
    printf("%s %s %s\n", ImGui::GetVersion(), ImGui::GetStyleColorName(ImGuiCol_Text), ImGui::GetKeyName(ImGuiKey_Tab));
  } else if (word == "red") {
    int n = 0;
    for (ImDrawList *l : ImGui::GetDrawData()->CmdLists)
      for (const ImDrawVert &v : l->VtxBuffer)
        n += v.col == IM_COL32(255, 0, 0, 255);
    printf("%d red\n", n);
  } else if (word == "paper") {
    printf("%.2f\n", ImGui::GetStyle().Colors[ImGuiCol_WindowBg].x);
  } else if (word == "move") {
    ImGui::SetWindowPos("Kept", ImVec2(123, 45));
    frame();
  } else if (word == "kept") {
    printf("%.0f %.0f\n", place.x, place.y);
  }
}

int main() {
  IMGUI_CHECKVERSION();
  ImGui::CreateContext();
  ImGuiIO &io = ImGui::GetIO();
  io.DisplaySize = ImVec2(1920, 1080);
  io.IniFilename = nullptr;
  io.BackendFlags |= ImGuiBackendFlags_RendererHasTextures;
  ImGui::GetPlatformIO().Platform_SetClipboardTextFn = [](ImGuiContext *, const char *s) { copied = s; };
  ImGui::StyleColorsDark();
  std::string line;
  for (;;) {
    frame();
    struct pollfd in = {0, POLLIN, 0};
    char c;
    while (poll(&in, 1, 5) > 0) {
      if (read(0, &c, 1) <= 0)
        return 0;
      if (c != '\n') {
        line += c;
        continue;
      }
      if (line == "@@@")
        puts(line.c_str());
      else
        command(line);
      fflush(stdout);
      line.clear();
    }
  }
}
