package backend

// bufferedGauge is the instant metric of Autonity (metrics.BufferedGauge): go-smilo's metrics package, the one of
// go-ethereum, does not have it. The engine records the values as upstream does; nothing is kept.
type bufferedGauge struct{}

// Add records a value (nothing here).
func (bufferedGauge) Add(int64) {}
