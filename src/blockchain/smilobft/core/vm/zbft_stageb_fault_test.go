package vm

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/rules"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb/ledger"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// The rules of the paper on a stage B chain through the EVM (operation 0x16).

const (
	faultBond   = 50
	faultReward = 10
	faultPool   = 1000
	faultGasBig = 20_000_000
)

type faultChain struct {
	c         *stageBChain
	bks       []blst.SecretKey
	seals     []common.Address
	committee *types.Committee
}

// faultChainOf is a stage B chain with the rules on, four keys of the term 1 (messages of the block 105), the committee of its epoch recorded, a
// pool of the term and its coin in the account.
func faultChainOf(t *testing.T) *faultChain {
	c := stageBSetup(t)
	z := c.cfg.ZBFT
	z.SlashRuleBps, z.InnocenceWindow, z.AccountabilityRange, z.AccountabilityDelta = 2000, 20, 128, 5
	z.StageB.ReportBond, z.StageB.ReportReward = big.NewInt(faultBond), big.NewInt(faultReward)
	c.p = staking.ParamsOf(c.cfg.ChainID, z)
	f := &faultChain{c: c}
	var members []types.CommitteeMember
	for i := 0; i < 4; i++ {
		nk, err := crypto.GenerateKey()
		require.NoError(t, err)
		bk, err := blst.RandKey()
		require.NoError(t, err)
		seal, bls := crypto.PubkeyToAddress(nk.PublicKey), bk.PublicKey().Marshal()
		nf, commit, relayer := common.BigToHash(big.NewInt(int64(7+i))), common.BigToHash(big.NewInt(int64(80+i))), common.Address{0xaa}
		msg := staking.AnonKeyMessage(c.p.ChainID, 1, seal, bls, nf, commit, relayer)
		sig, err := crypto.Sign(crypto.Keccak256(msg), nk)
		require.NoError(t, err)
		require.NoError(t, staking.RegisterAnonKey(c.db, c.p, 1, nf, commit, relayer, staking.AnonKey{Seal: seal, BLS: bls, POP: bk.POPProof(msg).Marshal(), SealSig: sig}))
		f.bks, f.seals = append(f.bks, bk), append(f.seals, seal)
		members = append(members, types.CommitteeMember{Address: seal, VotingPower: big.NewInt(1), ConsensusKeyBytes: bls})
	}
	f.committee = &types.Committee{Members: members}
	require.NoError(t, f.committee.Enrich())
	staking.RecordCommittee(c.db, c.p, c.p.EpochOf(105), f.seals)
	staking.AddToRewardPool(c.db, c.p, 105, big.NewInt(faultPool))
	c.db.AddBalance(staking.Address, uint256.NewInt(faultPool), big.NewInt(0), tracing.BalanceChangeUnspecified)
	return f
}

func (f *faultChain) signer(i int) message.Signer {
	bk := f.bks[i]
	return func(h common.Hash) blst.Signature { return bk.Sign(h[:]) }
}

func (f *faultChain) proposal(i int, r int64, h uint64, vr int64) *message.LightProposal {
	block := types.NewBlockWithHeader(&types.Header{Number: new(big.Int).SetUint64(h)})
	return message.NewPropose(r, h, vr, block, f.signer(i), &f.committee.Members[i]).ToLight()
}

func (f *faultChain) prevote(i int, r int64, h uint64, v common.Hash) *message.Prevote {
	return message.NewPrevote(r, h, v, f.signer(i), &f.committee.Members[i], f.committee.Len())
}

func (f *faultChain) precommit(i int, r int64, h uint64, v common.Hash) *message.Precommit {
	return message.NewPrecommit(r, h, v, f.signer(i), &f.committee.Members[i], f.committee.Len())
}

func (f *faultChain) data(t *testing.T, p *rules.Proof) []byte {
	raw, err := rules.EncodeProof(p)
	require.NoError(t, err)
	rep, err := staking.EncodeFaultReport(&staking.FaultReport{Seals: f.seals, Proof: raw})
	require.NoError(t, err)
	return append([]byte{StageBOpFault}, rep...)
}

func (f *faultChain) po() (*rules.Proof, *message.LightProposal) {
	prop := f.proposal(0, 1, 105, 0)
	return &rules.Proof{Type: rules.Accusation, Rule: rules.PO, Message: prop, OffenderIndex: 0}, prop
}

func (f *faultChain) innocence(prop *message.LightProposal) *rules.Proof {
	votes := make([]message.Vote, 3)
	for i := range votes {
		votes[i] = f.prevote(i, 0, 105, prop.Value())
	}
	return &rules.Proof{Type: rules.Innocence, Rule: rules.PO, Message: prop, OffenderIndex: 0, Evidences: []message.Msg{message.AggregatePrevotesSingle(votes)}}
}

func (f *faultChain) pn() *rules.Proof {
	return &rules.Proof{Type: rules.Misbehaviour, Rule: rules.PN, Message: f.proposal(0, 1, 105, -1), OffenderIndex: 0,
		Evidences: []message.Msg{f.precommit(0, 0, 105, common.Hash{0xaa})}}
}

// reserve is the coin the account must hold: the notes, the pools of the terms and the bonds.
func (f *faultChain) reserve(t *testing.T) {
	l, err := ledger.New(f.c.db, f.c.p, nil)
	require.NoError(t, err)
	tot := staking.ReadTotals(f.c.db)
	owed := new(big.Int).Add(l.Shielded(), new(big.Int).Add(tot.Rewards, tot.Bonds))
	require.Equal(t, owed.String(), f.c.db.GetBalance(staking.Address).ToBig().String(), "the account holds what the notes, the pools and the bonds are owed, and no more")
}

func TestStageBFaultAccusationTakesTheBondAndAnswerLocksItInThePool(t *testing.T) {
	f := faultChainOf(t)
	c := f.c
	accuser, accused := common.HexToAddress("0xa1"), common.HexToAddress("0xa2")
	c.db.AddBalance(accuser, uint256.NewInt(1000), big.NewInt(0), tracing.BalanceChangeUnspecified)
	c.db.AddBalance(accused, uint256.NewInt(1000), big.NewInt(0), tracing.BalanceChangeUnspecified)
	acc, prop := f.po()
	data := f.data(t, acc)
	rep, _ := staking.DecodeFaultReport(data[1:])

	out, left, err := c.evm(120, accuser, 1).Call(accuser, staking.Address, data, faultGasBig, uint256.NewInt(faultBond), false)
	require.NoError(t, err, string(out))
	require.Equal(t, faultGasBig-staking.FaultGas(rep), left, "the gas of a proof of the rules, by its size and its committee")
	require.Equal(t, int64(1000-faultBond), c.db.GetBalance(accuser).ToBig().Int64())
	require.Equal(t, int64(faultBond), staking.ReadTotals(c.db).Bonds.Int64())
	_, ok := staking.OpenAccusation(c.db, c.p, f.seals[0])
	require.True(t, ok)
	f.reserve(t)

	// the accused answers, from any account, with no coin
	out, _, err = c.evm(125, accused, 1).Call(accused, staking.Address, f.data(t, f.innocence(prop)), faultGasBig, uint256.NewInt(0), false)
	require.NoError(t, err, string(out))
	require.Equal(t, int64(1000-faultBond), c.db.GetBalance(accuser).ToBig().Int64(), "the accuser lost the bond")
	require.Zero(t, staking.ReadTotals(c.db).Bonds.Sign())
	require.Equal(t, int64(faultPool+faultBond), staking.RewardPool(c.db, 1).Int64())
	require.False(t, staking.Guilty(c.db, f.seals[0]))
	f.reserve(t)
}

func TestStageBFaultValueIsRefusedAndReturned(t *testing.T) {
	f := faultChainOf(t)
	c := f.c
	sender := common.HexToAddress("0xa1")
	c.db.AddBalance(sender, uint256.NewInt(1000), big.NewInt(0), tracing.BalanceChangeUnspecified)
	acc, prop := f.po()
	for _, v := range []uint64{0, faultBond - 1, faultBond + 1} {
		before := c.root()
		out, _, err := c.evm(120, sender, 1).Call(sender, staking.Address, f.data(t, acc), faultGasBig, uint256.NewInt(v), false)
		require.Equal(t, ErrExecutionReverted, err)
		require.Contains(t, string(out), "the bond of an accusation")
		require.Equal(t, before, c.root(), "the call reverted whole, the coin with it (value %d)", v)
	}
	// a proof of misbehaviour and an innocence proof take no coin
	before := c.root()
	_, _, err := c.evm(120, sender, 1).Call(sender, staking.Address, f.data(t, f.pn()), faultGasBig, uint256.NewInt(1), false)
	require.Equal(t, ErrExecutionReverted, err)
	require.Equal(t, before, c.root())
	_, _, err = c.evm(120, sender, 1).Call(sender, staking.Address, f.data(t, acc), faultGasBig, uint256.NewInt(faultBond), false)
	require.NoError(t, err)
	before = c.root()
	_, _, err = c.evm(121, sender, 2).Call(sender, staking.Address, f.data(t, f.innocence(prop)), faultGasBig, uint256.NewInt(1), false)
	require.Equal(t, ErrExecutionReverted, err)
	require.Equal(t, before, c.root())
	// the gas: below the cost of the proof the call runs out of gas and nothing moves
	before = c.root()
	_, _, err = c.evm(121, sender, 2).Call(sender, staking.Address, f.data(t, f.innocence(prop)), 1_000_000, uint256.NewInt(0), false)
	require.Equal(t, ErrOutOfGas, err)
	require.Equal(t, before, c.root())
}

func TestStageBFaultMisbehaviourPaysTheReporterAndLogsTheVerdict(t *testing.T) {
	f := faultChainOf(t)
	c := f.c
	reporter := common.HexToAddress("0xa1")
	out, _, err := c.evm(120, reporter, 1).Call(reporter, staking.Address, f.data(t, f.pn()), faultGasBig, uint256.NewInt(0), false)
	require.NoError(t, err, string(out))
	require.Equal(t, int64(faultReward), c.db.GetBalance(reporter).ToBig().Int64(), "paid at once from the pool of the term of the key")
	require.Equal(t, int64(faultPool-faultReward), staking.RewardPool(c.db, 1).Int64())
	rate, guilty := staking.GuiltyRate(c.db, f.seals[0])
	require.True(t, guilty)
	require.Equal(t, uint64(2000), rate)
	logs := c.db.GetLogs(common.Hash{}, 0, common.Hash{}, 0)
	require.Len(t, logs, 1)
	require.Equal(t, stageBGuiltyTopic, logs[0].Topics[0])
	require.Equal(t, common.BytesToHash(f.seals[0].Bytes()), logs[0].Topics[1])
	require.Equal(t, common.BigToHash(big.NewInt(2000)).Bytes(), logs[0].Data)
	f.reserve(t)

	// a second proof of the same key: refused, nothing moves
	before := c.root()
	_, _, err = c.evm(121, reporter, 2).Call(reporter, staking.Address, f.data(t, f.pn()), faultGasBig, uint256.NewInt(0), false)
	require.Equal(t, ErrExecutionReverted, err)
	require.Equal(t, before, c.root())
}

func TestStageBFaultIsNotAnonymousAndNeedsTheRules(t *testing.T) {
	require.False(t, IsAnonymousOp(StageBOpFault))
	require.False(t, IsAnonymousOp(StageBOpReport))
	require.Zero(t, StageBGasOf(StageBOpFault), "its gas is the one of its proof (staking.FaultGas)")
	f := faultChainOf(t)
	c := f.c
	to := staking.Address
	tx := types.NewTx(&types.LegacyTx{To: &to, Data: f.data(t, f.pn()), Gas: faultGasBig})
	require.False(t, IsAnonymousTx(c.cfg, tx), "an ordinary call: it can fail, it has no lane")

	// a chain which does not enforce the rules has no such operation
	g := stageBSetup(t)
	sender := common.HexToAddress("0xa1")
	before := g.root()
	out, _, err := g.evm(120, sender, 1).Call(sender, staking.Address, f.data(t, f.pn()), faultGasBig, uint256.NewInt(0), false)
	require.Equal(t, ErrExecutionReverted, err)
	require.NotEmpty(t, out)
	require.Equal(t, before, g.root())
}

// forwarder is the code of a contract which calls the staking account with its own calldata and the value it was given, and returns the
// result of the call (1 or 0) as a word: a contract which accuses (depth 1).
func forwarder() []byte {
	code := []byte{
		0x36, 0x60, 0x00, 0x60, 0x00, 0x37, // calldatacopy(0, 0, calldatasize)
		0x60, 0x00, 0x60, 0x00, // retSize, retOffset
		0x36, 0x60, 0x00, // argsSize, argsOffset
		0x34, // value
		0x73,
	}
	code = append(code, staking.Address.Bytes()...)
	code = append(code, 0x62, 0x17, 0xd7, 0x84, 0xf1) // gas 25,000,000, call
	code = append(code, 0x60, 0x00, 0x52, 0x60, 0x20, 0x60, 0x00, 0xf3)
	return code
}

func TestStageBFaultFromAContractTakesTheBondOfTheCall(t *testing.T) {
	f := faultChainOf(t)
	c := f.c
	sender, contract := common.HexToAddress("0xa1"), common.HexToAddress("0xc0de")
	c.db.AddBalance(sender, uint256.NewInt(1000), big.NewInt(0), tracing.BalanceChangeUnspecified)
	c.db.SetCode(contract, forwarder())
	acc, prop := f.po()
	out, _, err := c.evm(120, sender, 1).Call(sender, contract, f.data(t, acc), 40_000_000, uint256.NewInt(faultBond), false)
	require.NoError(t, err, string(out))
	require.Equal(t, common.BigToHash(big.NewInt(1)).Bytes(), out, "the call of the contract to the staking account succeeded")
	require.Equal(t, int64(faultBond), staking.ReadTotals(c.db).Bonds.Int64())
	require.Zero(t, c.db.GetBalance(contract).Uint64(), "the bond went on to the staking account")
	a, ok := staking.OpenAccusation(c.db, c.p, f.seals[0])
	require.True(t, ok)
	require.Equal(t, contract, a.Reporter, "the accuser is the contract: it is paid by the block, which runs none of its code")
	f.reserve(t)

	// a wrong value through the contract: the inner call reverts, the contract returns 0 and the coin stays with it
	other, _ := f.po()
	other.OffenderIndex, other.Message = 1, f.proposal(1, 1, 105, 0)
	out, _, err = c.evm(121, sender, 2).Call(sender, contract, f.data(t, other), 40_000_000, uint256.NewInt(faultBond+1), false)
	require.NoError(t, err)
	require.Equal(t, make([]byte, 32), out)
	require.Equal(t, int64(faultBond), staking.ReadTotals(c.db).Bonds.Int64(), "no bond taken")
	require.Equal(t, uint64(faultBond+1), c.db.GetBalance(contract).Uint64())
	_ = prop
	f.reserve(t)
}

func TestStageBFaultIsNotReachedByTheOtherKindsOfCall(t *testing.T) {
	f := faultChainOf(t)
	c := f.c
	sender := common.HexToAddress("0xa1")
	data := f.data(t, f.pn())
	evm := c.evm(120, sender, 1)
	before := c.root()
	_, _, err := evm.StaticCall(sender, staking.Address, data, faultGasBig, false)
	require.NoError(t, err)
	_, _, err = evm.DelegateCall(sender, sender, staking.Address, data, faultGasBig, uint256.NewInt(0), false)
	require.NoError(t, err)
	_, _, err = evm.CallCode(sender, staking.Address, data, faultGasBig, uint256.NewInt(0), false)
	require.NoError(t, err)
	require.Equal(t, before, c.root(), "none of them runs the operation: no verdict, no payment")
	require.False(t, staking.Guilty(c.db, f.seals[0]))
}

// A state in which the account holds less than the reward (the counters broke) reverts the proof and leaves the key not guilty: the call is
// refused whole.
func TestStageBFaultRefusesARewardTheAccountCannotPay(t *testing.T) {
	f := faultChainOf(t)
	c := f.c
	reporter := common.HexToAddress("0xa1")
	have := c.db.GetBalance(staking.Address)
	c.db.SubBalance(staking.Address, new(uint256.Int).Sub(have, uint256.NewInt(faultReward-1)), big.NewInt(0), tracing.BalanceChangeUnspecified)
	before := c.root()
	out, _, err := c.evm(120, reporter, 1).Call(reporter, staking.Address, f.data(t, f.pn()), faultGasBig, uint256.NewInt(0), false)
	require.Equal(t, ErrExecutionReverted, err)
	require.Contains(t, string(out), errStageBBalance.Error())
	require.Equal(t, before, c.root())
	require.False(t, staking.Guilty(c.db, f.seals[0]))
}

// A report which a state check refuses (the same accusation sent by a second node) costs the decoding and the checks, not the pairings.
func TestStageBFaultRefusedByAStateCheckCostsOnlyTheChecks(t *testing.T) {
	f := faultChainOf(t)
	c := f.c
	a, b := common.HexToAddress("0xa1"), common.HexToAddress("0xa2")
	for _, x := range []common.Address{a, b} {
		c.db.AddBalance(x, uint256.NewInt(1000), big.NewInt(0), tracing.BalanceChangeUnspecified)
	}
	acc, _ := f.po()
	data := f.data(t, acc)
	_, _, err := c.evm(120, a, 1).Call(a, staking.Address, data, faultGasBig, uint256.NewInt(faultBond), false)
	require.NoError(t, err)
	before := c.root()
	out, left, err := c.evm(121, b, 2).Call(b, staking.Address, data, faultGasBig, uint256.NewInt(faultBond), false)
	require.Equal(t, ErrExecutionReverted, err)
	require.Contains(t, string(out), staking.ErrAccusationOpen.Error())
	require.Equal(t, uint64(faultGasBig-staking.FaultGasChecks), left, "only the checks were paid")
	require.Equal(t, before, c.root())
	require.Equal(t, uint64(1000), c.db.GetBalance(b).Uint64(), "the bond is back")
}

// With gas for the checks and not for the proof the call runs out of gas and leaves nothing.
func TestStageBFaultOutOfGasBeforeTheProofLeavesNothing(t *testing.T) {
	f := faultChainOf(t)
	c := f.c
	a := common.HexToAddress("0xa1")
	c.db.AddBalance(a, uint256.NewInt(1000), big.NewInt(0), tracing.BalanceChangeUnspecified)
	acc, _ := f.po()
	data := f.data(t, acc)
	rep, _ := staking.DecodeFaultReport(data[1:])
	before := c.root()
	_, _, err := c.evm(120, a, 1).Call(a, staking.Address, data, staking.FaultGas(rep)-1, uint256.NewInt(faultBond), false)
	require.Equal(t, ErrOutOfGas, err)
	require.Equal(t, before, c.root())
	require.Equal(t, uint64(1000), c.db.GetBalance(a).Uint64())
	_, _, err = c.evm(120, a, 1).Call(a, staking.Address, data, staking.FaultGas(rep), uint256.NewInt(faultBond), false)
	require.NoError(t, err, "exactly FaultGas is enough")
	_, _, err = c.evm(120, a, 1).Call(a, staking.Address, data, staking.FaultGasChecks-1, uint256.NewInt(0), false)
	require.Equal(t, ErrOutOfGas, err, "less than the checks")
}
