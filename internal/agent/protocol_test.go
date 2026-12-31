package agent

import (
	"maps"
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestProtocol(t *testing.T) {
	b, err := os.ReadFile("protocol.go")
	if err != nil {
		t.Fatal(err)
	}
	numbers := func(text, pattern string) map[string]string {
		out := map[string]string{}
		for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(text, -1) {
			out[strings.ToLower(strings.ReplaceAll(m[1], "_", ""))] = m[2]
		}
		return out
	}
	ours, its := numbers(string(b), `\bop(\w+) *= (\d+)`), numbers(string(agentC), `\bOP_(\w+) = (\d+)`)
	if len(its) == 0 || !maps.Equal(ours, its) {
		t.Errorf("requests: %v, but in agent.c %v", ours, its)
	}
	texts := regexp.MustCompile(`= (".*")`).FindAllStringSubmatch(string(b), -1)
	if len(texts) == 0 {
		t.Error("found no texts")
	}
	for _, m := range texts {
		if !strings.Contains(string(agentC), strings.TrimSuffix(m[1], `"`)) {
			t.Errorf("agent.c never says %s", m[1])
		}
	}
}
