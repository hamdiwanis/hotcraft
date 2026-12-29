package obj

import "testing"

func TestReword(t *testing.T) {
	to := map[Label]string{{"", "task_9"}: "task_7", {"show", "hits_8"}: "hits_7", {"show", "hits_7"}: "hits_11", {"_Z4worki", "hits_8"}: "hits_123", {"_Z4worki", "n8"}: "n9"}
	for _, c := range []struct {
		macho    bool
		is, want string
	}{
		{false, "hits_8@show", "hits_7@show"},
		{false, "show.hits_7", "show.hits_11"},
		{false, "show::hits_8", "show::hits_7"},
		{false, "variable work(int)::hits_8", "variable work(int)::hits_8"},
		{false, "at hits_8@show+0", "at hits_7@show+0"},
		{false, "_ZZ4workiE6hits_8", "_ZZ4workiE8hits_123"},
		{false, "_ZGVZ4workiE6hits_8", "_ZGVZ4workiE8hits_123"},
		{false, "_ZZL6task_9vE1n", "_ZZL6task_7vE1n"},
		{false, "_ZN12_GLOBAL__N_16task_9Ev", "_ZN12_GLOBAL__N_16task_7Ev"},
		{false, "_ZN3ab16task_9Ev", "_ZN3ab16task_7Ev"},
		{false, "_Z16task_9_and_otherv", "_Z16task_9_and_otherv"},
		{false, "task_91", "task_91"},
		{false, "my_task_9", "my_task_9"},
		{false, "_task_9", "_task_9"},
		{false, "_ZZ4workiE2n8", "_ZZ4workiE2n9"},
		{true, "_task_9", "_task_7"},
		{true, "_show.hits_8", "_show.hits_7"},
		{true, "__ZZ4workiE6hits_8", "__ZZ4workiE8hits_123"},
	} {
		if got := (&File{MachO: c.macho}).reword(c.is, to); got != c.want {
			t.Errorf("%s: %s, want %s", c.is, got, c.want)
		}
	}
}
