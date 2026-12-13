package trace

import "time"

type usage struct {
	user, sys, childUser, childSys time.Duration
	rssKiB, childRSSKiB            int64
}

func (u usage) self() time.Duration {
	return u.user + u.sys
}

func (u usage) children() time.Duration {
	return u.childUser + u.childSys
}
