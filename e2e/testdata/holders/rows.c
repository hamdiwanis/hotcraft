#include "rows.h"
#include <unistd.h>

volatile int row;

void *counting(void *unused) {
	register const int *mine = row_list();
	for (;;) {
		row = mine[1];
		usleep(1000);
	}
	return unused;
}
