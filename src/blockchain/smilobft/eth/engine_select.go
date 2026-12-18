package eth

import (
	"errors"
	"fmt"
	"strings"

	"github.com/ethereum/go-ethereum/log"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/eth/ethconfig"
	"go-smilo/src/blockchain/smilobft/params"
)

// engineKeys are the keys of the genesis config which name a consensus engine, in the order of CreateConsensusEngine.
// `ethash` is not one of them: the built-in configs carry an empty ethash section, and the engine of such a chain is
// the one of the node (see noEngineSectionEngine). Proof of work is the key `pow`.
var engineKeys = []string{"clique", "sport", "sportDAO", "istanbul", "tendermint", "qbft", "hotstuff", "raft", "jolteon", "chainedhotstuff", "monadbft", "fasthotstuff", "pow", "zbft"}

// ErrNoProofOfWork is the error of a PowMode which asks for the real proof of work (the test and the shared modes).
var ErrNoProofOfWork = errors.New("PowMode asks for proof of work, without the pow key in the genesis config: add pow (with noSmiloPay), or use another consensus engine")

// ErrNoEngine is the error of a chain which names no engine and has no terminal total difficulty: the node would not
// check the headers of its blocks.
var ErrNoEngine = errors.New("the genesis config names no consensus engine and has no terminalTotalDifficulty: " +
	"set one of the keys " + strings.Join(engineKeys, ", ") + ", or terminalTotalDifficulty for a chain driven through the Engine API")

// engineSections lists the engines which the chain config names.
func engineSections(c *params.ChainConfig) []string {
	var names []string
	for i, set := range []bool{c.Clique != nil, c.Sport != nil, c.SportDAO != nil, c.Istanbul != nil, c.Tendermint != nil, c.QBFT != nil, c.HotStuff != nil, c.Raft != nil, c.Jolteon != nil, c.ChainedHotStuff != nil, c.MonadBFT != nil, c.FastHotStuff != nil, c.PoW != nil, c.ZBFT != nil} {
		if set {
			names = append(names, engineKeys[i])
		}
	}
	return names
}

// checkEngineSections refuses a config which names more than one engine: the node would take the first and ignore the
// others, and the chain would run an engine its author did not mean.
func checkEngineSections(c *params.ChainConfig) error {
	if names := engineSections(c); len(names) > 1 {
		return fmt.Errorf("the genesis config names more than one consensus engine (%s): keep one", strings.Join(names, ", "))
	}
	return nil
}

// noEngineSectionEngine is the engine of a chain whose config names none of the engines. The zero value of the mode,
// which every dumped config file carries, means "not set":
//   - with a terminal total difficulty the chain is driven through the Engine API, and the engine is the one of the
//     headers before the terminal difficulty (eth.New wraps it with the beacon engine). On a chain with isSmilo these
//     headers are not checked at all (consensus/ethash skips the rules for them), so a terminal difficulty above zero
//     is refused: such a chain would follow unchecked headers up to it.
//   - without one the node refuses to start.
//
// The fake modes of the tests are chosen by the mode on purpose, and are logged.
func noEngineSectionEngine(c *params.ChainConfig, mode ethconfig.Mode) (consensus.Engine, error) {
	switch mode {
	case ethconfig.ModeFake:
		log.Warn("Ethash used in fake mode: the seals are not checked")
		return ethash.NewFaker(), nil
	case ethconfig.ModeTest, ethconfig.ModeShared:
		// the modes of the real proof of work, which is not in the node any more (the numbers stay: a config file has them)
		return nil, ErrNoProofOfWork
	case ethconfig.ModeFullFake:
		log.Error("Ethash used in full fake mode: the node accepts every header without any check")
		return ethash.NewFullFaker(), nil
	case ethconfig.ModeNormal:
	default:
		return nil, fmt.Errorf("unknown PowMode %d", mode)
	}
	if c.TerminalTotalDifficulty == nil {
		return nil, ErrNoEngine
	}
	if c.IsSmilo && c.TerminalTotalDifficulty.Sign() > 0 {
		return nil, errors.New("terminalTotalDifficulty above zero with isSmilo and no consensus engine: the headers before it would not be checked")
	}
	return ethash.NewFaker(), nil
}
