package jest

import "fmt"

// Fold returns the shard results with each cut file reported once, in the first shard that ran it: a test counts with
// the status of the group that ran it, and stays pending or todo only when no group ran it.
func (p Plan) Fold(shards []Results) []Results {
	if len(p.Cut) == 0 {
		return shards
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
			foldFile(dst, f)
		}
	}
	return out
}

func foldFile(dst *FileResult, f FileResult) {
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
		if ran(t) && (!ran(dst.Tests[i]) || t.Status == StatusFailed) {
			dst.Tests[i] = t
		}
	}
}

func ran(t TestResult) bool {
	return t.Status == StatusPassed || t.Status == StatusFailed
}
