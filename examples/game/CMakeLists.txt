cmake_minimum_required(VERSION 3.20)
project(game CXX)

if(NOT CMAKE_BUILD_TYPE)
	set(CMAKE_BUILD_TYPE Debug) # hotcraft needs a build without optimisation
endif()
set(CMAKE_CXX_STANDARD 17)
set(CMAKE_EXPORT_COMPILE_COMMANDS ON)

find_package(SDL3 REQUIRED)
add_executable(game main.cpp rules.cpp level.cpp draw.cpp shapes.cpp)
target_link_libraries(game SDL3::SDL3)
target_compile_options(game PRIVATE -Wall -Wextra)
