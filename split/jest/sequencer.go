package jest

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

//go:embed sequencer.js
var sequencerJS []byte

// SequencerName is the file WriteSequencer writes: a Jest testSequencer whose shard asks shinsoku for the plan.
const SequencerName = "shinsoku-sequencer.js"

// WriteSequencer writes the testSequencer into dir and returns its path.
func WriteSequencer(dir string) (string, error) {
	path := filepath.Join(dir, SequencerName)
	if err := os.WriteFile(path, sequencerJS, 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// Assign plans the files Jest listed into opts.Count shards and returns the plan and the listed paths of shard index, as given.
// A path listed once per project it runs in is planned once and expected that many times; only whole files are assigned.
func Assign(opts Options, index int, paths []string) (Plan, []string, error) {
	if opts.Level != "" && opts.Level != LevelFile {
		return Plan{}, nil, fmt.Errorf("%w: one Jest process runs whole files only", ErrInvalidInput)
	}
	if index < 1 || index > opts.Count {
		return Plan{}, nil, fmt.Errorf("%w: shard %d of %d", ErrInvalidInput, index, opts.Count)
	}
	files, given, repeats, err := resolveFiles(opts.Dir, paths)
	if err != nil {
		return Plan{}, nil, err
	}
	opts.Files, opts.Repeats = files, repeats
	plan, err := Build(opts)
	if err != nil {
		return Plan{}, nil, err
	}
	keep := []string{}
	if index > len(plan.Shards) {
		return plan, keep, nil
	}
	for _, u := range plan.Shards[index-1].Units {
		keep = append(keep, given[u.File])
	}
	slices.Sort(keep)
	return plan, keep, nil
}

// ShardCommand returns the argv of the one Jest process that lists the suite, takes shard index of count through
// the sequencer and runs it, writing its --json report to outputFile.
func ShardCommand(launch []string, args []string, index, count int, sequencer, outputFile string) ([]string, error) {
	if outputFile == "" || sequencer == "" || len(launch) == 0 || index < 1 || index > count {
		return nil, fmt.Errorf("%w: a shard command needs a launcher, a sequencer, an output file and 1 <= index <= count", ErrInvalidInput)
	}
	if err := checkArgs(args); err != nil {
		return nil, err
	}
	argv := slices.Concat(launch, []string{"--json", "--outputFile=" + outputFile}, args)
	return append(argv, fmt.Sprintf("--shard=%d/%d", index, count), "--testSequencer="+sequencer), nil
}

// EmptyShard reports whether shard index of a plan that lists files got none, so Jest's "no tests found" is not a failure.
func (p Plan) EmptyShard(index int) bool {
	return len(p.Files) > 0 && index >= 1 && index <= len(p.Shards) && len(p.Shards[index-1].Units) == 0
}

var configNames = []string{"jest.config.js", "jest.config.ts", "jest.config.mjs", "jest.config.cjs", "jest.config.cts", "jest.config.mts", "jest.config.json", "package.json"}

// ConfiguresSequencer reports whether the Jest config named by --config, or found in dir, mentions testSequencer.
// It reads the text only, so a mention anywhere in those files counts and a sequencer set by a file they import does not.
func ConfiguresSequencer(dir string, args []string) bool {
	var texts []string
	for _, arg := range args {
		name, value, _ := strings.Cut(arg, "=")
		if name != "--config" && name != "-c" {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(value), "{") {
			texts = append(texts, value)
			continue
		}
		if !filepath.IsAbs(value) {
			value = filepath.Join(dir, value)
		}
		if raw, err := os.ReadFile(filepath.Clean(value)); err == nil {
			texts = append(texts, string(raw))
		}
	}
	for _, name := range configNames {
		if raw, err := os.ReadFile(filepath.Clean(filepath.Join(dir, name))); err == nil {
			texts = append(texts, string(raw))
		}
	}
	return slices.ContainsFunc(texts, func(text string) bool { return strings.Contains(text, "testSequencer") })
}
