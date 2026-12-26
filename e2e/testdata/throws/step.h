#pragma once

struct Error {
	int code;
};

struct Step {
	int (*go)(Step *);
	Step *next;
	int *tidied;
};

struct Tidy {
	int *to, n;
	~Tidy() { *to += n; }
};

extern "C" {
int app_throws(Step *);
int app_passes(Step *);
int app_catches(Step *);
int engine_throws(Step *);
int engine_passes(Step *);
int engine_catches(Step *);
}
