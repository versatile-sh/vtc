//go:build unix && !linux

package tooladmit

func watch(_ int, done <-chan struct{}) int64 {
	<-done
	return 0
}
