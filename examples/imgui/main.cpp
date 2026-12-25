#include "imgui.h"
#include "imgui_impl_glfw.h"
#include "imgui_impl_opengl3.h"
#include <GLFW/glfw3.h>

static ImVec4 background = {0.125f, 0.1875f, 0.25f, 1};

static void ui() {
	static int clicks = 0;
	ImGui::Begin("Tools");
	if (ImGui::Button("Click me")) clicks++;
	ImGui::Text("%d clicks", clicks);
	ImGui::End();
}

static void frame(GLFWwindow *window) {
	glfwPollEvents();
	ImGui_ImplOpenGL3_NewFrame();
	ImGui_ImplGlfw_NewFrame();
	ImGui::NewFrame();
	ui();
	ImGui::Render();
	glClearColor(background.x, background.y, background.z, 1);
	glClear(GL_COLOR_BUFFER_BIT);
	ImGui_ImplOpenGL3_RenderDrawData(ImGui::GetDrawData());
	glfwSwapBuffers(window);
}

int main() {
	if (!glfwInit()) return 1;
	glfwWindowHint(GLFW_CONTEXT_VERSION_MAJOR, 3);
	glfwWindowHint(GLFW_CONTEXT_VERSION_MINOR, 2);
	glfwWindowHint(GLFW_OPENGL_FORWARD_COMPAT, GLFW_TRUE);
	glfwWindowHint(GLFW_OPENGL_PROFILE, GLFW_OPENGL_CORE_PROFILE);
	GLFWwindow *window = glfwCreateWindow(640, 360, "Dear ImGui", nullptr, nullptr);
	if (!window) return 1;
	glfwMakeContextCurrent(window);
	glfwSwapInterval(1);
	ImGui::CreateContext();
	ImGui_ImplGlfw_InitForOpenGL(window, true);
	ImGui_ImplOpenGL3_Init("#version 150");
	while (!glfwWindowShouldClose(window)) frame(window);
	glfwTerminate();
}
