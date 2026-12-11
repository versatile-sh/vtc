package gotest

import (
	"fmt"
	"maps"
	"strconv"
	"strings"

	"github.com/versatile-sh/shinsoku/port"
)

// CIStep returns step without the -p flag of its flags option, and that flag's value ("" when there is none), so a
// shard of the multi-machine mode, one go test command on its own machine, can keep go's package limit that the split
// refuses for shards sharing one machine; the last -p wins, as in go test. The step must be put through the same checks
// as any other, and the caller adds -p back to the flags it passes to each shard.
func CIStep(step port.Step) (port.Step, string, error) {
	if step.Split == nil || len(step.Split.Options["flags"]) == 0 {
		return step, "", nil
	}
	fields := strings.Fields(strings.Join(step.Split.Options["flags"], " "))
	var kept []string
	p := ""
	for i := 0; i < len(fields); i++ {
		name, value, hasValue := flagName(fields[i])
		if !isFlag(fields[i]) || name != "p" {
			kept = append(kept, fields[i])
			continue
		}
		if !hasValue {
			if i+1 >= len(fields) {
				return step, "", invalid(step.ID, "has the flag "+fields[i]+" in flags without a value", "write it as -p=N")
			}
			i++
			value = fields[i]
		}
		if n, err := strconv.Atoi(value); err != nil || n < 1 {
			return step, "", invalid(step.ID, fmt.Sprintf("has -p %s in flags, which is not a positive number", value), "write it as -p=N with N at least 1")
		}
		p = value
	}
	if p == "" {
		return step, "", nil
	}
	split := *step.Split
	split.Options = maps.Clone(step.Split.Options)
	split.Options["flags"] = []string{strings.Join(kept, " ")}
	step.Split = &split
	_, want, err := parseOptions(step)
	if err != nil {
		return step, "", err
	}
	step.Run = []string{want}
	return step, p, nil
}
