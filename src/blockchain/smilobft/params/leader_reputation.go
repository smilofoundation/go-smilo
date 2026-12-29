package params

import "fmt"

// Leader reputation of Jolteon, chained HotStuff, Fast-HotStuff and MonadBFT (consensus/jvals, docs/jolteon.md): the leaders of the rounds follow a schedule
// in which each validator has as many places as its weight, which depends on whether the validator authored a block in the last Window
// blocks (read at a checkpoint of the chain). A validator which is down has the small weight and leads rarely. With equal weights the
// schedule is the rotation.
const (
	DefaultActiveWeight   = 10
	DefaultInactiveWeight = 1
	// MinReputationWindow is the shortest window: a shorter one calls a validator inactive for a few rounds of bad luck.
	MinReputationWindow = 8
	// MaxReputationWindow bounds the walk of headers a node does once at each checkpoint.
	MaxReputationWindow = 1024
	// MaxReputationWeight bounds the schedule: it has as many places as the sum of the weights of the list, built once for each list and anchor.
	MaxReputationWeight = 100
	// ReputationWindowPerValidator is how many blocks of the window each validator of the genesis needs: a validator which is up leads
	// one round in n, so a shorter window would call live validators inactive.
	ReputationWindowPerValidator = 3
)

// LeaderReputation is the genesis key "leader-reputation". It is of the genesis: the leader of every block depends on it, so it cannot
// change on a chain which has blocks, and a node of a release without it refuses the blocks.
type LeaderReputation struct {
	Window         uint64 `json:"window"`                    // the blocks which are read, ending at the checkpoint
	ActiveWeight   uint64 `json:"active-weight,omitempty"`   // of a validator which authored a block in the window (0: 10)
	InactiveWeight uint64 `json:"inactive-weight,omitempty"` // of one which did not (0: 1)
}

func (r *LeaderReputation) active() uint64 {
	if r.ActiveWeight == 0 {
		return DefaultActiveWeight
	}
	return r.ActiveWeight
}

func (r *LeaderReputation) inactive() uint64 {
	if r.InactiveWeight == 0 {
		return DefaultInactiveWeight
	}
	return r.InactiveWeight
}

// Check refuses a window or weights which are out of range, for a chain of n validators at the genesis (the validators can grow by
// votes: the window is the one of the genesis list, size it for the largest list). One validator has nobody to choose from. A nil
// reputation, or a window of 0, is the rotation.
func (r *LeaderReputation) Check(engine string, n int) error {
	if r == nil || r.Window == 0 {
		return nil
	}
	if r.Window < MinReputationWindow || r.Window > MaxReputationWindow {
		return fmt.Errorf("%s: leader-reputation window %d is out of range, between %d and %d", engine, r.Window, MinReputationWindow, MaxReputationWindow)
	}
	if n < 2 {
		return fmt.Errorf("%s: leader-reputation needs at least two validators, the genesis has %d", engine, n)
	}
	if r.Window < uint64(ReputationWindowPerValidator*n) {
		return fmt.Errorf("%s: leader-reputation window %d is too short for %d validators, at least %d", engine, r.Window, n, ReputationWindowPerValidator*n)
	}
	if r.ActiveWeight > MaxReputationWeight || r.InactiveWeight > MaxReputationWeight {
		return fmt.Errorf("%s: leader-reputation weights are at most %d", engine, MaxReputationWeight)
	}
	if r.active() < r.inactive() {
		return fmt.Errorf("%s: leader-reputation active weight %d is below the inactive weight %d", engine, r.active(), r.inactive())
	}
	return nil
}

// ChainedReputation is the leader reputation of a Jolteon, chained HotStuff, Fast-HotStuff or MonadBFT chain: nil for the rotation.
func (c *ChainConfig) ChainedReputation() *LeaderReputation {
	var r *LeaderReputation
	switch {
	case c.Jolteon != nil:
		r = c.Jolteon.LeaderReputation
	case c.ChainedHotStuff != nil:
		r = c.ChainedHotStuff.LeaderReputation
	case c.FastHotStuff != nil:
		r = c.FastHotStuff.LeaderReputation
	case c.MonadBFT != nil:
		r = c.MonadBFT.LeaderReputation
	}
	if r == nil || r.Window == 0 {
		return nil
	}
	return r
}

// CheckLeaderReputationChange refuses a change of the leader reputation once the chain has blocks: it decides the leader of every
// block, so the blocks which are there would not verify. A plain error like the one of the BLS keys: the node does not start.
func (c *ChainConfig) CheckLeaderReputationChange(newcfg *ChainConfig) error {
	o, n := c.ChainedReputation(), newcfg.ChainedReputation()
	if o == nil && n == nil {
		return nil
	}
	if o == nil || n == nil || o.Window != n.Window || o.active() != n.active() || o.inactive() != n.inactive() {
		return fmt.Errorf("the leader-reputation of the genesis cannot change on a chain which has blocks")
	}
	return nil
}
