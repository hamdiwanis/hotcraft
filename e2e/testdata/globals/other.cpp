#include "track.h"

static std::map<int, std::string> names{{1, "one"}};

int from_other() { return (int)names.size(); }
