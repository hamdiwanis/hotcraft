CFLAGS = -g -O0
CXXFLAGS = -g -O0 -std=c++17
DEPS = -MMD -MP

SOURCES = $(filter-out tool.cpp, $(wildcard *.cpp))
OBJECTS = $(SOURCES:.cpp=.o) util.o

app: $(OBJECTS) lib
	$(CXX) $(CXXFLAGS) -o $@ $(OBJECTS) -Llib -lpart

%.o: %.cpp config.h
	$(CXX) $(CXXFLAGS) $(DEPS) -c $< -o $@

util.o: util.c
	$(CC) $(CFLAGS) $(DEPS) -c util.c

lib:
	$(MAKE) -C lib CFLAGS="$(CFLAGS)"

# What a configure script does.
config.h:
	echo 'int main(void) { return 0; }' > conftest.c
	$(CC) -o conftest conftest.c
	rm conftest conftest.c
	touch $@

# Another program, with a function of the same name.
tool: tool.cpp
	$(CXX) -g -o $@ tool.cpp

clean:
	rm -f app tool *.o *.d
	$(MAKE) -C lib clean

.PHONY: lib clean
-include *.d
