//go:build race

package importer

// raceDetector reports that this test binary is instrumented by the race
// detector, whose own bookkeeping is counted as allocation by the runtime.
// The allocation ceilings mean nothing then, so they are only applied in an
// ordinary build; everything else those tests check is checked in both.
const raceDetector = true
