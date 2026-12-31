#define APART __attribute__((noinline))
#define COUNT(t) ((int)(sizeof(t) / sizeof *(t)))
struct key {
  const char *name;
  int (*fn)(int);
};
static const int costs[] = {1, 2, 3};
extern const struct key keys[];
extern const int nkeys;
int more(void);
int title_size(char *to);
