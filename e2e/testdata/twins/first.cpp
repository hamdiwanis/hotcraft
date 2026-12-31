struct Timer {
  int stop() { return 10; }
};
struct Node {
  int a;
  void clear() { a = 0; }
};
static struct {
  Node node;
  int after;
} two;

int first() {
  two.after = 7;
  two.node.clear();
  return Timer().stop() * 10 + two.after;
}
