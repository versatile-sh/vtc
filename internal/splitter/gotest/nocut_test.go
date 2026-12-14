package gotest_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/splitter/gotest"
	"github.com/versatile-sh/vtc/port"
)

func TestNoCutTakesTestNamesAndPackagePatternsAndRefusesABadOne(t *testing.T) {
	ok := step(port.Split{Target: time.Minute})
	ok.Split.Options["nocut"] = []string{"TestCompareAll", "example.com/m/pkg Test*"}
	if _, err := (gotest.Splitter{}).Whole(ok); err != nil {
		t.Fatalf("a valid nocut was refused: %v", err)
	}
	for _, pat := range []string{"[", ""} {
		bad := step(port.Split{Target: time.Minute})
		bad.Split.Options["nocut"] = []string{pat}
		if _, err := (gotest.Splitter{}).Whole(bad); !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "nocut pattern") {
			t.Errorf("nocut %q: err = %v", pat, err)
		}
	}
}
