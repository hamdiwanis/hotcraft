package agent

import (
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/image"
)

// The unwinder of a library that is gone isn't called any more.
func TestUnwinderGone(t *testing.T) {
	c := connect(t, "#include <unistd.h>\nint main() { char c; return read(0, &c, 1); }\n")
	images, err := c.Images()
	if err != nil {
		t.Fatal(err)
	}
	code := make([]byte, 24)
	le.PutUint64(code, c.FirstPool)
	gone := unwinder{image.Unwinder{Register: 16, Search: 16}, images[len(images)-1].ID + 100}
	if _, err := c.request(opUnwind, aboutUnwind(code, true, []unwinder{gone})); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Images(); err != nil {
		t.Errorf("the program is gone too: %v", err)
	}
}
