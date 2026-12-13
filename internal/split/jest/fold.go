package jest

import "fmt"

// Fold returns the shard results with each cut file reported once, in the first shard that ran it, and fails when a
// test ran in two groups; a test keeps the status of the group that ran it, pending or todo only when none did.
func (p Plan) Fold(shards []Results) ([]Results, error) {
	if len(p.Cut) == 0 {
		return shards, nil
	}
	out := make([]Results, len(shards))
	first := map[string][2]int{}
	for i, s := range shards {
		out[i] = s
		out[i].Files = nil
		for _, f := range s.Files {
			if _, cut := p.Cut[f.Path]; !cut {
				out[i].Files = append(out[i].Files, f)
				continue
			}
			at, seen := first[f.Path]
			if !seen {
				first[f.Path] = [2]int{i, len(out[i].Files)}
				f.Tests = append([]TestResult(nil), f.Tests...)
				out[i].Files = append(out[i].Files, f)
				continue
			}
			dst := &out[at[0]].Files[at[1]]
			if err := foldFile(dst, f); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func foldFile(dst *FileResult, f FileResult) error {
	if f.Status == StatusFailed || dst.Status != StatusFailed && f.Status == StatusPassed {
		dst.Status = f.Status
	}
	if dst.Message == "" {
		dst.Message = f.Message
	}
	dst.Start = min(dst.Start, f.Start)
	dst.End = max(dst.End, f.End)
	index := map[string]int{}
	count := map[string]int{}
	for i, t := range dst.Tests {
		count[t.Name]++
		index[fmt.Sprintf("%s\x00%d", t.Name, count[t.Name])] = i
	}
	seen := map[string]int{}
	for _, t := range f.Tests {
		seen[t.Name]++
		key := fmt.Sprintf("%s\x00%d", t.Name, seen[t.Name])
		i, ok := index[key]
		if !ok {
			index[key] = len(dst.Tests)
			dst.Tests = append(dst.Tests, t)
			continue
		}
		if ran(t) && ran(dst.Tests[i]) {
			return fmt.Errorf("%s: test %q ran in two groups", dst.Path, t.Name)
		}
		if ran(t) {
			dst.Tests[i] = t
		}
	}
	return nil
}

func ran(t TestResult) bool {
	return t.Status == StatusPassed || t.Status == StatusFailed
}
