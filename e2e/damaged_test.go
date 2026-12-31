package e2e

import (
	"path/filepath"
	"strings"
	"testing"
)

// A program can write into files that aren't its own, here into the agent's
// connection. hcc says so at the next save, and starts it again if it can.
func TestDamagedConnection(t *testing.T) {
	t.Parallel()
	const good = "total += x;"
	spoil := func(a *app) (bad string) {
		bad = `total += x; if (!access("` + filepath.Join(a.dir, "spoil") + `", F_OK)) { signal(SIGPIPE, SIG_IGN); for (int fd = 3; fd < 1100; fd++) send(fd, "MMMMMMMM", 8, 0); }`
		a.patched(a.edit("main.cpp", "#include <unistd.h>", "#include <sys/socket.h>\n#include <unistd.h>", good, bad), "step(int)", "*")
		a.touch("spoil")
		a.next()
		a.next()
		return bad
	}
	t.Run("goes on", func(t *testing.T) {
		t.Parallel()
		a := start(t)
		spoil(a)
		before := a.next()
		if said := a.edit("main.cpp", `"v1"`, `"v2"`); !strings.Contains(said, "damaged") || strings.Contains(said, "✓") {
			t.Errorf("hcc says %s", said)
		}
		a.want(a.next(), "label", "v1", "pid", before["pid"])
	})
	t.Run("build", func(t *testing.T) {
		t.Parallel()
		a := startRebuild(t, "app")
		bad := spoil(a)
		a.restarted(a.next(), "main.cpp", bad, good, `"v1"`, `"v2"`)
		a.want(a.next(), "label", "v2")
	})
}
