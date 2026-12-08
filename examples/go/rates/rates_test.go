package rates

import (
	"fmt"
	"testing"
	"time"
)

func TestConvert(t *testing.T) {
	for i := range 100 {
		t.Run(fmt.Sprintf("case-%03d", i), func(t *testing.T) {
			time.Sleep(4 * time.Millisecond)
			if got, want := Convert(i*100, 10000), i*100; got != want {
				t.Fatalf("Convert(%d, 10000) = %d, want %d", i*100, got, want)
			}
		})
	}
}
