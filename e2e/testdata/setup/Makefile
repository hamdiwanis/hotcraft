CXXFLAGS = -g -O0

app: main.o part.o
	$(CXX) $^ -o $@

main.o part.o: part.h

clean:
	rm -f app *.o
