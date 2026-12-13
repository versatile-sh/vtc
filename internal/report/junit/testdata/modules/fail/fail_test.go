package fail

import "testing"

func TestFail(t *testing.T) {
	t.Fatal("values differ")
}

func TestPar(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"a", "b"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if name == "b" {
				t.Error("subtest broke")
			}
		})
	}
}
