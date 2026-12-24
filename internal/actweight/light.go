package actweight

import "newton/internal/store"

// A measure is light if it stays within the three thresholds at once, bounds included.
const (
	LightDurationMS = 2000
	LightPeakBytes  = 100 << 20
	LightCPUMS      = 1000
)

// Light reports whether the measured command was short and light in both RAM and CPU. A measure whose peak RAM or
// CPU time is unknown is not light.
func Light(m store.CommandMeasure) bool {
	return m.PeakBytes != nil && m.CPUMS != nil &&
		m.DurationMS <= LightDurationMS && *m.PeakBytes <= LightPeakBytes && *m.CPUMS <= LightCPUMS
}

// RealWeight returns the weight a measure deserves: 0 if it is light, else the band of its load for the share sh.
// known is false if the load is unknown.
func RealWeight(m store.CommandMeasure, sh Share) (weight int, known bool) {
	load, known := Load(m, sh)
	if !known || Light(m) {
		return 0, known
	}
	return Band(load), true
}
