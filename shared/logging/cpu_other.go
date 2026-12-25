//go:build !linux

package logging

func cpuSeconds() (float64,bool) { return 0,false }
