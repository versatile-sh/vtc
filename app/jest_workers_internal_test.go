package app

import "testing"

func TestJestWorkersReadsOnlyAnExplicitCount(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want int
	}{
		{nil, 0},
		{[]string{"--maxWorkers=3"}, 3},
		{[]string{"--maxWorkers", "2"}, 2},
		{[]string{"-w", "5"}, 5},
		{[]string{"-w=4"}, 4},
		{[]string{"--maxWorkers=50%"}, 0},
		{[]string{"--max-workers", "25%"}, 0},
		{[]string{"--maxWorkers=bad"}, 0},
	} {
		if got := jestWorkers(tc.args); got != tc.want {
			t.Errorf("jestWorkers(%q) = %d, want %d", tc.args, got, tc.want)
		}
	}
}
