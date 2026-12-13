package jest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
)

func decodeCoverage(raw []byte) (map[string]map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out map[string]map[string]any
	if err := dec.Decode(&out); err != nil || out == nil {
		return nil, fmt.Errorf("%w: istanbul coverage json", ErrInvalidInput)
	}
	return out, nil
}

func encodeCoverage(cov map[string]map[string]any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(cov); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// NormalizeCoverage rewrites an Istanbul coverage-final.json with sorted keys, so two reports compare byte for byte.
func NormalizeCoverage(raw []byte) ([]byte, error) {
	cov, err := decodeCoverage(raw)
	if err != nil {
		return nil, err
	}
	return encodeCoverage(cov)
}

// MergeCoverage unions Istanbul coverage-final.json documents and sums the counts of a file found in several parts.
// The output is normalized; a file must keep the same maps in every part.
func MergeCoverage(parts ...[]byte) ([]byte, error) {
	out := map[string]map[string]any{}
	for _, raw := range parts {
		cov, err := decodeCoverage(raw)
		if err != nil {
			return nil, err
		}
		for _, path := range slices.Sorted(maps.Keys(cov)) {
			prev, ok := out[path]
			if !ok {
				out[path] = cov[path]
				continue
			}
			if err := addFile(path, prev, cov[path]); err != nil {
				return nil, err
			}
		}
	}
	return encodeCoverage(out)
}

func addFile(path string, dst, src map[string]any) error {
	for _, key := range slices.Sorted(maps.Keys(src)) {
		sv := src[key]
		dv, ok := dst[key]
		if !ok {
			dst[key] = sv
			continue
		}
		switch key {
		case "s", "f":
			sum, err := sumCounts(path, key, dv, sv)
			if err != nil {
				return err
			}
			dst[key] = sum
		case "b":
			sum, err := sumBranches(path, dv, sv)
			if err != nil {
				return err
			}
			dst[key] = sum
		default:
			if !reflect.DeepEqual(dv, sv) {
				return fmt.Errorf("%w: coverage of %s differs in %s between parts", ErrInvalidInput, path, key)
			}
		}
	}
	return nil
}

func count(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	i, err := strconv.ParseInt(n.String(), 10, 64)
	return i, err == nil && i >= 0
}

func add(a, b any) (json.Number, bool) {
	x, okX := count(a)
	y, okY := count(b)
	if !okX || !okY || x > 1<<62 || y > 1<<62 {
		return "", false
	}
	return json.Number(strconv.FormatInt(x+y, 10)), true
}

func sumCounts(path, key string, a, b any) (any, error) {
	am, okA := a.(map[string]any)
	bm, okB := b.(map[string]any)
	if !okA || !okB || len(am) != len(bm) {
		return nil, fmt.Errorf("%w: coverage of %s has a different %s map", ErrInvalidInput, path, key)
	}
	for id, bv := range bm {
		sum, ok := add(am[id], bv)
		if !ok {
			return nil, fmt.Errorf("%w: coverage of %s has a bad %s count at %s", ErrInvalidInput, path, key, id)
		}
		am[id] = sum
	}
	return am, nil
}

func sumBranches(path string, a, b any) (any, error) {
	am, okA := a.(map[string]any)
	bm, okB := b.(map[string]any)
	if !okA || !okB || len(am) != len(bm) {
		return nil, fmt.Errorf("%w: coverage of %s has a different b map", ErrInvalidInput, path)
	}
	for id, bv := range bm {
		al, okL := am[id].([]any)
		bl, okM := bv.([]any)
		if !okL || !okM || len(al) != len(bl) {
			return nil, fmt.Errorf("%w: coverage of %s has a different branch at %s", ErrInvalidInput, path, id)
		}
		for i := range bl {
			sum, ok := add(al[i], bl[i])
			if !ok {
				return nil, fmt.Errorf("%w: coverage of %s has a bad branch count at %s", ErrInvalidInput, path, id)
			}
			al[i] = sum
		}
	}
	return am, nil
}
