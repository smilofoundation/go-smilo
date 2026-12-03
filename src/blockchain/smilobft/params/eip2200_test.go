package params

import "testing"

// go-ethereum 1.9.23 renamed the constants of EIP-2200 to the names of the specification
// and kept their values. The values are what the chain's gas depends on: a change of one
// is a change of what old blocks replay to.
func TestEIP2200Values(t *testing.T) {
	for _, c := range []struct {
		name string
		got  uint64
		want uint64
	}{
		{"SstoreSentryGasEIP2200", SstoreSentryGasEIP2200, 2300},
		{"SloadGasEIP2200 (a no-op or dirty SSTORE)", SloadGasEIP2200, 800},
		{"SstoreSetGasEIP2200", SstoreSetGasEIP2200, 20000},
		{"SstoreResetGasEIP2200", SstoreResetGasEIP2200, 5000},
		{"SstoreClearsScheduleRefundEIP2200", SstoreClearsScheduleRefundEIP2200, 15000},
		// the refunds for resetting to the original value, as the specification gives them
		{"refund of a slot reset to its original zero", SstoreSetGasEIP2200 - SloadGasEIP2200, 19200},
		{"refund of a slot reset to its original value", SstoreResetGasEIP2200 - SloadGasEIP2200, 4200},
	} {
		if c.got != c.want {
			t.Errorf("%s: have %d, want %d", c.name, c.got, c.want)
		}
	}
}
