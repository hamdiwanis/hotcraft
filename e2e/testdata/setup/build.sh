#!/bin/sh
set -e
${CXX:-c++} -g -O0 main.cpp part.cpp -o app
