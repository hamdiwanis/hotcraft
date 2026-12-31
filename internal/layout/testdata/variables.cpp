extern thread_local int elsewhere;
thread_local int calls;
namespace deep {
static thread_local long own;
static int plain;
}
struct Box {
	static float size;
};
float Box::size;
int f() {
	static thread_local char n;
	int local = 1;
	return ++calls + (int)++deep::own + ++n + elsewhere + local + ++deep::plain;
}
