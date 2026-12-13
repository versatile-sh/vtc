package insight

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
)

// Frame is one function of a sampled stack and the source line it was at.
type Frame struct {
	Func string
	File string
	Line int64
}

// Stack is one sampled call stack, leaf first, and its values in the order of Profile.Types.
type Stack struct {
	Frames []Frame
	Values []int64
}

// Profile is a decoded profile: the names of its sample values, the wall time it covers and its stacks.
type Profile struct {
	Types         []string
	DurationNanos int64
	Stacks        []Stack
}

// Total sums the sample value named typ, such as cpu or alloc_space; ok is false when the profile has no such value.
func (p Profile) Total(typ string) (int64, int, bool) {
	i := slices.Index(p.Types, typ)
	if i < 0 {
		return 0, -1, false
	}
	var sum int64
	for _, s := range p.Stacks {
		if i < len(s.Values) {
			sum += s.Values[i]
		}
	}
	return sum, i, true
}

var errProfile = errors.New("not a profile")

// ParseProfile decodes a gzipped or plain profile written by runtime/pprof.
func ParseProfile(data []byte) (Profile, error) {
	if len(data) > 1 && data[0] == 0x1f && data[1] == 0x8b {
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return Profile{}, err
		}
		if data, err = io.ReadAll(zr); err != nil {
			return Profile{}, err
		}
	}
	var (
		strs      = map[uint64]string{}
		types     [][2]uint64
		samples   [][2][]uint64
		locations = map[uint64][][2]uint64{}
		functions = map[uint64][2]uint64{}
		duration  uint64
	)
	pair := func(b []byte, a, z int) ([2]uint64, error) {
		var out [2]uint64
		err := fields(b, func(n, _ int, v uint64, _ []byte) error {
			switch n {
			case a:
				out[0] = v
			case z:
				out[1] = v
			}
			return nil
		})
		return out, err
	}
	err := fields(data, func(num int, _ int, v uint64, b []byte) error {
		switch num {
		case 1:
			t, err := pair(b, 1, 2)
			types = append(types, t)
			return err
		case 2:
			var sample [2][]uint64
			err := fields(b, func(n, w int, v uint64, p []byte) error {
				if n != 1 && n != 2 {
					return nil
				}
				got, err := uints(w, v, p)
				sample[n-1] = append(sample[n-1], got...)
				return err
			})
			samples = append(samples, sample)
			return err
		case 4:
			var id uint64
			var lines [][2]uint64
			err := fields(b, func(n, _ int, v uint64, p []byte) error {
				switch n {
				case 1:
					id = v
				case 4:
					l, err := pair(p, 1, 2)
					lines = append(lines, l)
					return err
				}
				return nil
			})
			locations[id] = lines
			return err
		case 5:
			id, err := pair(b, 1, 0)
			if err != nil {
				return err
			}
			f, err := pair(b, 2, 4)
			functions[id[0]] = f
			return err
		case 6:
			strs[uint64(len(strs))] = string(b)
		case 10:
			duration = v
		}
		return nil
	})
	if err != nil {
		return Profile{}, err
	}
	p := Profile{DurationNanos: signed(duration)}
	for _, t := range types {
		p.Types = append(p.Types, strs[t[0]])
	}
	for _, s := range samples {
		st := Stack{Values: make([]int64, len(s[1]))}
		for i, v := range s[1] {
			st.Values[i] = signed(v)
		}
		for _, loc := range s[0] {
			for _, l := range locations[loc] {
				f := functions[l[0]]
				st.Frames = append(st.Frames, Frame{Func: strs[f[0]], File: strs[f[1]], Line: signed(l[1])})
			}
		}
		p.Stacks = append(p.Stacks, st)
	}
	return p, nil
}

func signed(v uint64) int64 {
	if v > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(v)
}

func uints(wire int, v uint64, packed []byte) ([]uint64, error) {
	if wire == 0 {
		return []uint64{v}, nil
	}
	var out []uint64
	for len(packed) > 0 {
		x, n := varint(packed)
		if n <= 0 {
			return nil, errProfile
		}
		out = append(out, x)
		packed = packed[n:]
	}
	return out, nil
}

func fields(b []byte, each func(num, wire int, v uint64, payload []byte) error) error {
	for len(b) > 0 {
		key, n := varint(b)
		if n <= 0 {
			return errProfile
		}
		b = b[n:]
		num, wire := int(key>>3), int(key&7)
		var v uint64
		var payload []byte
		switch wire {
		case 0:
			if v, n = varint(b); n <= 0 {
				return errProfile
			}
			b = b[n:]
		case 1:
			if len(b) < 8 {
				return errProfile
			}
			b = b[8:]
		case 2:
			size, n := varint(b)
			if n <= 0 || size > math.MaxInt32 {
				return errProfile
			}
			end := n + int(size)
			if end > len(b) {
				return errProfile
			}
			payload, b = b[n:end], b[end:]
		case 5:
			if len(b) < 4 {
				return errProfile
			}
			b = b[4:]
		default:
			return fmt.Errorf("%w: wire type %d", errProfile, wire)
		}
		if err := each(num, wire, v, payload); err != nil {
			return err
		}
	}
	return nil
}

func varint(b []byte) (uint64, int) {
	var x uint64
	for i := 0; i < len(b) && i < 10; i++ {
		x |= uint64(b[i]&0x7f) << (7 * i)
		if b[i] < 0x80 {
			return x, i + 1
		}
	}
	return 0, 0
}
