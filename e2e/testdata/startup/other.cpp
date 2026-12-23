#define OTHER_FILE
#include "shared.h"

int hidden(int n) { return n; }

std::string other(int n) { return std::to_string(twice(n)) + std::to_string(twice(0.5)); }
