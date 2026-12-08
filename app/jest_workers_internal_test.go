package app

import "testing"

func TestJestWorkersReadsEveryMaxWorkersForm(t *testing.T) {
	env := Env{CPUs: 8}
	for _, tc := range []struct {
		args []string
		want int
	}{
		{nil, 7},
		{[]string{"--maxWorkers=3"}, 3},
		{[]string{"--maxWorkers", "2"}, 2},
		{[]string{"-w", "5"}, 5},
		{[]string{"-w=4"}, 4},
		{[]string{"--maxWorkers=50%"}, 4},
		{[]string{"--max-workers", "25%"}, 2},
		{[]string{"-w=1%"}, 1},
		{[]string{"--maxWorkers=bad"}, 7},
	} {
		if got := jestWorkers(env, tc.args); got != tc.want {
			t.Errorf("jestWorkers(%q) = %d, want %d", tc.args, got, tc.want)
		}
	}
}
