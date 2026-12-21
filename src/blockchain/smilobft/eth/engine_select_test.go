package eth

import (
	"strings"
	"errors"
	"github.com/ethereum/go-ethereum/common"
	"math/big"
	"testing"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/clique"
	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/eth/ethconfig"
	"go-smilo/src/blockchain/smilobft/params"
)

// noParent is a chain which knows no header: a faker which checks the rules answers ErrUnknownAncestor for a header,
// the full faker answers nil.
type noParent struct{ consensus.ChainHeaderReader }

func (noParent) GetHeader(_ common.Hash, number uint64) *types.Header { return nil }

func orphan() *types.Header {
	return &types.Header{Number: big.NewInt(5), Difficulty: big.NewInt(1), Extra: []byte("an orphan")}
}

func createEngine(t *testing.T, c *params.ChainConfig, mode ethconfig.Mode) (consensus.Engine, error) {
	t.Helper()
	cfg := &ethconfig.Config{PowMode: mode}
	return CreateConsensusEngine(nil, c, cfg, nil, false, rawdb.NewMemoryDatabase(), nil, nil, nil, nil)
}

// A chain which names no engine, without a terminal total difficulty, does not start (before the guard it got the
// full faker, which accepts every header).
func TestNoEngineAndNoTerminalDifficultyIsRefused(t *testing.T) {
	for name, c := range map[string]*params.ChainConfig{
		"empty config":      {ChainID: big.NewInt(7)},
		"empty ethash":      {ChainID: big.NewInt(7), Ethash: new(params.EthashConfig)},
		"built-in mainnet":  params.MainnetChainConfig,
		"all ethash forks":  params.AllEthashProtocolChanges,
		"isSmilo ethash {}": {ChainID: big.NewInt(7), Ethash: new(params.EthashConfig), IsSmilo: true},
	} {
		t.Run(name, func(t *testing.T) {
			e, err := createEngine(t, c, ethconfig.ModeNormal)
			if !errors.Is(err, ErrNoEngine) || e != nil {
				t.Fatalf("got engine %v, error %v: want ErrNoEngine", e, err)
			}
		})
	}
}

// A chain with a terminal total difficulty is driven through the Engine API: the engine is a faker which checks the
// rules of the headers, never the full faker.
func TestTerminalDifficultyGivesAFakerWhichChecksHeaders(t *testing.T) {
	c := &params.ChainConfig{ChainID: big.NewInt(7), TerminalTotalDifficulty: big.NewInt(0), TerminalTotalDifficultyPassed: true}
	e, err := createEngine(t, c, ethconfig.ModeNormal)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.VerifyHeader(noParent{}, orphan(), false); !errors.Is(err, consensus.ErrUnknownAncestor) {
		t.Fatalf("the engine of a terminal difficulty chain answered %v for a header without a parent: it must check", err)
	}
}

// With isSmilo, ethash skips its rules for the headers before the terminal difficulty: only zero is accepted.
func TestSmiloChainWithTerminalDifficultyAboveZeroIsRefused(t *testing.T) {
	c := &params.ChainConfig{ChainID: big.NewInt(7), IsSmilo: true, TerminalTotalDifficulty: big.NewInt(1000)}
	if _, err := createEngine(t, c, ethconfig.ModeNormal); err == nil {
		t.Fatal("isSmilo with a terminal difficulty above zero and no engine must be refused")
	}
	c.IsSmilo = false
	if _, err := createEngine(t, c, ethconfig.ModeNormal); err != nil {
		t.Fatalf("a chain without isSmilo checks its headers before the terminal difficulty: %v", err)
	}
}

// The modes of the tests are chosen by the mode, and each one is what its name says.
func TestExplicitModesStayAvailable(t *testing.T) {
	c := &params.ChainConfig{ChainID: big.NewInt(7)}
	full, err := createEngine(t, c, ethconfig.ModeFullFake)
	if err != nil {
		t.Fatal(err)
	}
	if err := full.VerifyHeader(noParent{}, orphan(), false); err != nil {
		t.Fatalf("the full faker must accept every header, got %v", err)
	}
	fake, err := createEngine(t, c, ethconfig.ModeFake)
	if err != nil {
		t.Fatal(err)
	}
	if err := fake.VerifyHeader(noParent{}, orphan(), false); !errors.Is(err, consensus.ErrUnknownAncestor) {
		t.Fatalf("the faker checks the rules, got %v", err)
	}
	// the modes of the real proof of work are refused: it is not in the node
	for _, m := range []ethconfig.Mode{ethconfig.ModeTest, ethconfig.ModeShared} {
		if e, err := createEngine(t, c, m); !errors.Is(err, ErrNoProofOfWork) || e != nil {
			t.Fatalf("mode %d: %v %v", m, e, err)
		}
	}
	if _, err := createEngine(t, c, ethconfig.Mode(99)); err == nil {
		t.Fatal("an unknown mode must be refused")
	}
}

// Two engine sections: the node used to take the first and ignore the other.
func TestMoreThanOneEngineIsRefused(t *testing.T) {
	c := &params.ChainConfig{ChainID: big.NewInt(7), Clique: &params.CliqueConfig{Period: 1, Epoch: 30000}, Sport: &params.SportConfig{}}
	if e, err := createEngine(t, c, ethconfig.ModeNormal); err == nil || e != nil {
		t.Fatalf("clique and sport together: got %v, %v", e, err)
	}
	if got := engineSections(c); len(got) != 2 || got[0] != "clique" || got[1] != "sport" {
		t.Fatalf("sections: %v", got)
	}
}

// Raft and another engine in one genesis: refused, as every pair is.
func TestRaftWithAnotherEngineIsRefused(t *testing.T) {
	c := &params.ChainConfig{ChainID: big.NewInt(7), Raft: &params.RaftConfig{}, QBFT: &params.QBFTConfig{}}
	if e, err := createEngine(t, c, ethconfig.ModeNormal); err == nil || e != nil {
		t.Fatalf("raft and qbft together: got %v, %v", e, err)
	}
	if got := engineSections(c); len(got) != 2 || got[0] != "qbft" || got[1] != "raft" {
		t.Fatalf("sections: %v", got)
	}
}

// A named engine is created, and an empty ethash section next to it does not count as a second engine.
func TestNamedEngineIsCreated(t *testing.T) {
	c := &params.ChainConfig{ChainID: big.NewInt(7), Ethash: new(params.EthashConfig), Clique: &params.CliqueConfig{Period: 1, Epoch: 30000}}
	e, err := createEngine(t, c, ethconfig.ModeNormal)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := e.(*clique.Clique); !ok {
		t.Fatalf("got %T, want the clique engine", e)
	}
}

// Every engine key of the table is the key of the config field (guards the order of engineSections).
func TestEngineSectionsNamesEveryEngine(t *testing.T) {
	for i, c := range []*params.ChainConfig{
		{Clique: &params.CliqueConfig{}},
		{Sport: &params.SportConfig{}},
		{SportDAO: &params.SportDAOConfig{}},
		{Istanbul: &params.IstanbulConfig{}},
		{Tendermint: &params.TendermintConfig{}},
		{QBFT: &params.QBFTConfig{}},
		{HotStuff: &params.HotStuffConfig{}},
		{Raft: &params.RaftConfig{}},
		{Jolteon: &params.JolteonConfig{}},
		{ChainedHotStuff: &params.ChainedHotStuffConfig{}},
		{MonadBFT: &params.MonadBFTConfig{}},
		{FastHotStuff: &params.FastHotStuffConfig{}},
		{PoW: &params.PoWConfig{}},
		{ZBFT: &params.ZBFTConfig{}},
	} {
		got := engineSections(c)
		if len(got) != 1 || got[0] != engineKeys[i] {
			t.Errorf("config %d: sections %v, want [%s]", i, got, engineKeys[i])
		}
	}
	if got := engineSections(&params.ChainConfig{Ethash: new(params.EthashConfig)}); len(got) != 0 {
		t.Errorf("an empty ethash section is not an engine, got %v", got)
	}
}

// The key `pow` is an engine: the real ethash, whatever PowMode the node config has, with the protocol of proof of work
// (no eth/69), and it needs an Ethereum chain: noSmiloPay, and no isSmilo.
func TestPoWKeyIsTheRealEngine(t *testing.T) {
	c := &params.ChainConfig{ChainID: big.NewInt(7), NoSmiloPay: true, PoW: &params.PoWConfig{ECIP1099Block: big.NewInt(120000)}}
	for _, mode := range []ethconfig.Mode{ethconfig.ModeNormal, ethconfig.ModeFullFake, ethconfig.ModeFake, ethconfig.ModeTest} {
		e, err := createEngine(t, c, mode)
		if err != nil {
			t.Fatalf("mode %d: %v", mode, err)
		}
		pow, ok := e.(*ethash.Ethash)
		if !ok {
			t.Fatalf("mode %d: engine %T", mode, e)
		}
		defer pow.Close()
		if pow.ProtocolOld().Consensus != "pow" || pow.ProtocolOld().HasVersion(69) {
			t.Fatalf("protocol %+v", pow.ProtocolOld())
		}
		// the real engine refuses a header which is right in everything but its seal, also with the PowMode of the fakers: the
		// error is the one of the seal (a faker would take it, an unknown parent would give another error)
		parent := &types.Header{Number: big.NewInt(0), Time: 1000, Difficulty: big.NewInt(131072), GasLimit: 8_000_000, UncleHash: types.EmptyUncleHash}
		child := &types.Header{
			Number: big.NewInt(1), ParentHash: parent.Hash(), Time: 1010, GasLimit: 8_000_000, UncleHash: types.EmptyUncleHash,
			Difficulty: ethash.CalcDifficulty(c, 1010, parent),
		}
		err = pow.VerifyHeader(fakeHeaderChain{cfg: c, parent: parent}, child, true)
		if err == nil || !(strings.Contains(err.Error(), "invalid mix digest") || strings.Contains(err.Error(), "invalid proof-of-work")) {
			t.Fatalf("mode %d: the engine of a pow chain did not refuse the seal of a header: %v", mode, err)
		}
	}
	for name, bad := range map[string]*params.ChainConfig{
		"no noSmiloPay": {ChainID: big.NewInt(7), PoW: &params.PoWConfig{}},
		"isSmilo":       {ChainID: big.NewInt(7), NoSmiloPay: true, IsSmilo: true, PoW: &params.PoWConfig{}},
		"negative fork": {ChainID: big.NewInt(7), NoSmiloPay: true, PoW: &params.PoWConfig{ECIP1099Block: big.NewInt(-1)}},
	} {
		if e, err := createEngine(t, bad, ethconfig.ModeNormal); err == nil || e != nil {
			t.Errorf("%s: engine %v, error %v", name, e, err)
		}
	}
	// and it is one engine among the others
	if err := checkEngineSections(&params.ChainConfig{PoW: &params.PoWConfig{}, QBFT: &params.QBFTConfig{}}); err == nil {
		t.Fatal("pow and qbft in one genesis")
	}
	if got := engineSections(&params.ChainConfig{PoW: &params.PoWConfig{}}); len(got) != 1 || got[0] != "pow" {
		t.Fatalf("sections %v", got)
	}
}

// fakeHeaderChain is a chain reader with a config and one header, the parent.
type fakeHeaderChain struct {
	consensus.ChainHeaderReader
	cfg    *params.ChainConfig
	parent *types.Header
}

func (f fakeHeaderChain) Config() *params.ChainConfig                 { return f.cfg }
func (f fakeHeaderChain) GetHeader(hash common.Hash, number uint64) *types.Header {
	if f.parent != nil && f.parent.Hash() == hash && f.parent.Number.Uint64() == number {
		return f.parent
	}
	return nil
}

// A node does not start a Smilo chain with chain ID 1: the V of a transaction of chain 1 (37, 38) is the V of a private
// one, and its sender would be another account (#297). An Ethereum chain with the ID starts.
func TestASmiloChainWithChainIDOneIsRefused(t *testing.T) {
	for name, c := range map[string]*params.ChainConfig{
		"istanbul":  {ChainID: big.NewInt(1), IsSmilo: true, Istanbul: &params.IstanbulConfig{}},
		"qbft":      {ChainID: big.NewInt(1), IsSmilo: true, QBFT: &params.QBFTConfig{}},
		"ethash":    {ChainID: big.NewInt(1), IsSmilo: true, Ethash: new(params.EthashConfig)},
		"no engine": {ChainID: big.NewInt(1), IsSmilo: true},
	} {
		if e, err := createEngine(t, c, ethconfig.ModeNormal); err == nil || e != nil || !strings.Contains(err.Error(), "chain ID 1") {
			t.Errorf("%s: engine %v, error %v", name, e, err)
		}
	}
	// the same chain without isSmilo is an Ethereum chain
	pow := &params.ChainConfig{ChainID: big.NewInt(1), NoSmiloPay: true, PoW: &params.PoWConfig{}}
	if e, err := createEngine(t, pow, ethconfig.ModeNormal); err != nil || e == nil {
		t.Fatalf("an Ethereum chain with ID 1: engine %v, error %v", e, err)
	}
}
