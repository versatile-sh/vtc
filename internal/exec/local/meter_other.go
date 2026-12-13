//go:build unix && !linux

package local

type meter struct{}

func startMeter() *meter { return &meter{} }

func (m *meter) stop() rusage { return rusage{} }

func containProcesses() (func(int), func()) { return func(int) {}, func() {} }
