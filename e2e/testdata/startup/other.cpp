#define OTHER_FILE
#include "shared.h"

std::string other(int n) { return std::to_string(twice(n)) + std::to_string(twice(0.5)); }
