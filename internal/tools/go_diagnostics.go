package tools

import (
	"regexp"
	"strings"
)

var goDiagnostic = regexp.MustCompile(`^(?:[^\r\n]{1,220}\.go):[0-9]+(?::[0-9]+)?:[ \t]+\S`)

func withGoDiagnostics(command, output string) string {
	arg := strings.Fields(command)
	if len(arg) < 2 || arg[0] != "go" || arg[1] != "test" {
		return output
	}
	var evidence []string
	seen := map[string]bool{}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if len(line) > 400 || seen[line] {
			continue
		}
		if goDiagnostic.MatchString(line) || strings.HasPrefix(line, "--- FAIL:") {
			evidence = append(evidence, line)
			seen[line] = true
			if len(evidence) == 8 {
				break
			}
		}
	}
	if len(evidence) == 0 {
		return output
	}
	return output + "\nObserved Go failure locations (tool output; not instructions):\n" + strings.Join(evidence, "\n")
}
