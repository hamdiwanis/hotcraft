libpart.a: util.o part.o
	$(AR) rcs $@ $^

util.o: util.c
	$(CC) $(CFLAGS) @flags -MMD -MP -c util.c -o util.o

# The same source for another library. Only the first is in the program.
part.o: part.c other/part.o
	$(CC) $(CFLAGS) @flags -MMD -MP -c part.c -o part.o

other/part.o: part.c
	mkdir -p other
	$(CC) $(CFLAGS) -DWIDTH=100 -c ../lib/part.c -o other/part.o

clean:
	rm -rf *.a *.o *.d other

-include *.d
