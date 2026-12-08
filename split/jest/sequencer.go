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
	for _, u := range plan.Shards[index-1].Units {
		keep = append(keep, given[u.File])
	}
	slices.Sort(keep)
	return plan, keep, nil
}

// ShardCommand returns the argv of the one Jest process that lists the suite, takes shard index of count through
// the sequencer and runs it, writing its --json report to outputFile. Jest exits 0 on a shard with no file.
func ShardCommand(launch []string, args []string, index, count int, sequencer, outputFile string) ([]string, error) {
	if outputFile == "" || sequencer == "" || len(launch) == 0 || index < 1 || index > count {
		return nil, fmt.Errorf("%w: a shard command needs a launcher, a sequencer, an output file and 1 <= index <= count", ErrInvalidInput)
	}
	if err := checkArgs(args); err != nil {
		return nil, err
	}
	argv := slices.Concat(launch, []string{"--json", "--outputFile=" + outputFile}, args)
	argv = append(argv, fmt.Sprintf("--shard=%d/%d", index, count), "--testSequencer="+sequencer)
	if !slices.ContainsFunc(args, func(a string) bool { name, _, _ := strings.Cut(a, "="); return name == "--passWithNoTests" }) {
		argv = append(argv, "--passWithNoTests")
	}
	return argv, nil
}
