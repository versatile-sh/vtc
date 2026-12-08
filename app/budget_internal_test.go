package app

import (
	"testing"
	"time"
)

func TestASplitStepTimeoutCountsOnlyTimeItsShardsRun(t *testing.T) {
	at := func(s int) time.Time { return time.Unix(1000+int64(s), 0) }
	var b budget
	timeout := 10 * time.Second
	if d := b.start(at(0), timeout); !d.Equal(at(10)) {
		t.Fatalf("first shard deadline %v, want %v", d, at(10))
	}
	if d := b.start(at(2), timeout); !d.Equal(at(10)) {
		t.Fatalf("a shard that starts while another runs shares the deadline: %v", d)
	}
	b.stop(at(3))
	b.stop(at(4))
	if d := b.start(at(60), timeout); !d.Equal(at(66)) {
		t.Fatalf("after 56s queued with no shard running, deadline %v, want %v: 4s spent, 6s left", d, at(66))
	}
	b.stop(at(61))
	if d := b.start(at(70), timeout); !d.Equal(at(75)) {
		t.Fatalf("deadline %v, want %v: 5s spent in two runs of shards", d, at(75))
	}
}
