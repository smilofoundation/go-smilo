package backend

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb/ledger"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/rpc"
)

// The reader of stage B for wallets (the namespace `zbft`). A wallet cannot read the state of the reserved account (its storage is
// keyed by hashes), so these methods give it what it needs to make a proof: the public inputs, the genesis notes, the pages of the verdict
// records and the roots of the closed lists. Every method reads one block (the head, or the block asked for) and says which block it is,
// so a wallet which makes several calls can see that the head moved between them. Nothing here writes, and nothing takes a note or a
// nullifier as an argument (a wallet which asked a node about its own nullifier would tell it which seat it is about to spend): the
// wallet cannot ask whether a note is spent, and the chain refuses a spent note when it is spent again.

// StageBMaxPage is the most records or roots one call returns.
const StageBMaxPage = 256

var (
	errNotStageB = errors.New("zbft: the chain is not stage B")
	errBigPage   = fmt.Errorf("zbft: at most %d entries a call", StageBMaxPage)
	errBadTerm   = errors.New("zbft: the term is out of range")
)

type stageBView struct {
	header *types.Header
	db     staking.StateDB
	p      *staking.Params
	l      *ledger.Ledger
}

// stageBAt opens the ledger at a block (the head when none is asked for), once: the answer of a call is all from this block.
func (api *API) stageBAt(at *rpc.BlockNumberOrHash) (*stageBView, error) {
	p := api.tendermint.stakingParams()
	if !p.StageB || p.StageBConfig == nil {
		return nil, errNotStageB
	}
	bc := api.tendermint.blockchain
	var header *types.Header
	switch {
	case at == nil:
		header = bc.CurrentBlock()
	case at.BlockHash != nil:
		header = bc.GetHeaderByHash(*at.BlockHash)
	case at.BlockNumber != nil && *at.BlockNumber >= 0:
		header = bc.GetHeaderByNumber(uint64(*at.BlockNumber))
	case at.BlockNumber != nil && (*at.BlockNumber == rpc.LatestBlockNumber || *at.BlockNumber == rpc.PendingBlockNumber):
		header = bc.CurrentBlock()
	default:
		return nil, errors.New("zbft: only a number, a hash, latest or pending name a block here")
	}
	if header == nil {
		return nil, errUnknownBlock
	}
	db, _, err := bc.StateAt(header.Root)
	if err != nil {
		return nil, err
	}
	l, err := ledger.New(db, p, nil)
	if err != nil {
		return nil, err
	}
	return &stageBView{header: header, db: db, p: p, l: l}, nil
}

// StageBBlock is the block an answer was read at.
type StageBBlock struct {
	Number hexutil.Uint64 `json:"blockNumber"`
	Hash   common.Hash    `json:"blockHash"`
}

func (v *stageBView) block() StageBBlock {
	return StageBBlock{Number: hexutil.Uint64(v.header.Number.Uint64()), Hash: v.header.Hash()}
}

// StageBRegistration is the window of the registration of the keys of the next term.
type StageBRegistration struct {
	Term       hexutil.Uint64 `json:"term"`
	Open       bool           `json:"open"`       // a registration for it is accepted in the next block
	CloseBlock hexutil.Uint64 `json:"closeBlock"` // the first block in which the freeze closes it
}

// StageBSettling is the settlement of the verdict list of the term which is judged next.
type StageBSettling struct {
	Term    hexutil.Uint64 `json:"term"`
	Written hexutil.Uint64 `json:"written"` // leaves of its list so far
	Keys    hexutil.Uint64 `json:"keys"`    // keys registered for it
}

// StageBInfo is everything a wallet needs from the chain to fill the public inputs of a proof.
type StageBInfo struct {
	StageBBlock
	NoteCount    hexutil.Uint64            `json:"noteCount"`
	GenesisNotes hexutil.Uint64            `json:"genesisNoteCount"`
	NoteRoot     common.Hash               `json:"noteRoot"` // the root now: a proof names a SEALED root, which a wallet checks with zbft_isKnownNoteRoot
	JudgedCount  hexutil.Uint64            `json:"judgedCount"`
	VerdictAcc   common.Hash               `json:"verdictAcc"`
	Live         hexutil.Uint64            `json:"live"`
	Shielded     *hexutil.Big              `json:"shielded"`
	Domain       common.Hash               `json:"domain"`
	SeatSize     *hexutil.Big              `json:"seatSize"`
	SeatFloor    *hexutil.Big              `json:"seatFloor"`
	RelayFee     *hexutil.Big              `json:"relayFee"`
	Term         hexutil.Uint64            `json:"term"`    // the term of the next block
	TermEnd      hexutil.Uint64            `json:"termEnd"` // the last block of that term
	RegMargin    hexutil.Uint64            `json:"regMargin"`
	NewNotesOpen bool                      `json:"newNotesOpen"` // a deposit or a bond is accepted in the next block
	Registration StageBRegistration        `json:"registration"`
	Settling     StageBSettling            `json:"settling"`
	Rules        *StageBRules              `json:"rules,omitempty"` // the rules of the paper, when the chain enforces them (operation 0x16)
	Gas          map[string]hexutil.Uint64 `json:"gas"`             // the gas LIMIT to give each operation: its cost with the most the intrinsic gas of its data can be under any rules (vm.StageBGasLimitOf); a transaction with no gas gets 90,000, which none of them fits, and one with the cost alone is short by the intrinsic gas
}

// StageBRules is the config of the rules of the paper (slash-rule-bps) of a stage B chain: what an accusation costs and how long it has.
type StageBRules struct {
	SlashRuleBps        hexutil.Uint64 `json:"slashRuleBps"`
	InnocenceWindow     hexutil.Uint64 `json:"innocenceWindow"`
	AccountabilityRange hexutil.Uint64 `json:"accountabilityRange"`
	AccountabilityDelta hexutil.Uint64 `json:"accountabilityDelta"`
	ReportBond          *hexutil.Big   `json:"reportBond"`   // the exact value of an accusation (operation 0x16)
	ReportReward        *hexutil.Big   `json:"reportReward"` // what the reporter of a guilty key is paid from the pool of its term (0x15 and 0x16)
	Bonds               *hexutil.Big   `json:"bonds"`        // the coin of the accusations which wait for their answer (the account holds it: it is not a seat or a pool)
}

// GetStageB is the state of stage B at a block (the head when none is named).
func (api *API) GetStageB(at *rpc.BlockNumberOrHash) (*StageBInfo, error) {
	v, err := api.stageBAt(at)
	if err != nil {
		return nil, err
	}
	return v.info(), nil
}

func (v *stageBView) info() *StageBInfo {
	next := v.header.Number.Uint64() + 1
	term := v.p.TermOf(next)
	regTerm := term + 1
	judged := v.l.Verdicts().JudgedCount()
	root := v.l.Root()
	info := &StageBInfo{
		StageBBlock:  v.block(),
		NoteCount:    hexutil.Uint64(v.l.Notes()),
		GenesisNotes: hexutil.Uint64(len(v.l.GenesisNotes())),
		NoteRoot:     root,
		JudgedCount:  hexutil.Uint64(judged),
		VerdictAcc:   v.l.VerdictAcc(),
		Live:         hexutil.Uint64(v.l.Live()),
		Shielded:     (*hexutil.Big)(v.l.Shielded()),
		Domain:       v.l.Domain(),
		SeatSize:     (*hexutil.Big)(new(big.Int).Set(v.p.SeatSize)),
		SeatFloor:    (*hexutil.Big)(v.l.SeatFloor()),
		RelayFee:     (*hexutil.Big)(v.l.RelayFee()),
		Term:         hexutil.Uint64(term),
		TermEnd:      hexutil.Uint64(v.p.TermStart(term+1) - 1),
		RegMargin:    hexutil.Uint64(v.l.RegMargin()),
		NewNotesOpen: v.l.NewNotesOpen(next),
		Registration: StageBRegistration{
			Term:       hexutil.Uint64(regTerm),
			Open:       staking.RegistrationWindow(v.db, v.p, regTerm, next) == nil,
			CloseBlock: hexutil.Uint64(v.p.TermStart(regTerm) - v.p.TermFreeze),
		},
		Settling: StageBSettling{
			Term:    hexutil.Uint64(judged),
			Written: hexutil.Uint64(v.l.Verdicts().Count(judged)),
			Keys:    hexutil.Uint64(staking.TermKeyCount(v.db, judged)),
		},
		Gas: map[string]hexutil.Uint64{},
	}
	if v.p.FaultsOn() {
		info.Rules = &StageBRules{SlashRuleBps: hexutil.Uint64(v.p.SlashRuleBps), InnocenceWindow: hexutil.Uint64(v.p.InnocenceWindow),
			AccountabilityRange: hexutil.Uint64(v.p.AccountabilityRange), AccountabilityDelta: hexutil.Uint64(v.p.AccountabilityDelta),
			ReportBond: (*hexutil.Big)(new(big.Int).Set(v.p.ReportBond())), ReportReward: (*hexutil.Big)(new(big.Int).Set(zeroIfNil(v.p.StageBConfig.ReportReward))),
			Bonds: (*hexutil.Big)(staking.ReadTotals(v.db).Bonds)}
	}
	for name, op := range map[string]byte{"deposit": 0x10, "register": 0x11, "exit": 0x12, "bond": 0x13, "unshield": 0x14} {
		info.Gas[name] = hexutil.Uint64(vm.StageBGasLimitOf(op))
	}
	return info
}

// StageBGenesisNotes are the commitments of the genesis notes in the order of the tree (the first leaves: no log tells of them).
type StageBGenesisNotes struct {
	StageBBlock
	Notes []common.Hash `json:"notes"`
}

// GetGenesisNotes is the genesis notes of a stage B chain.
func (api *API) GetGenesisNotes() (*StageBGenesisNotes, error) {
	v, err := api.stageBAt(nil)
	if err != nil {
		return nil, err
	}
	return &StageBGenesisNotes{StageBBlock: v.block(), Notes: v.l.GenesisNotes()}, nil
}

// IsKnownNoteRoot tells if a root is one of the sealed roots a proof may name at a block. The root is public (it is the head of the
// tree), so asking about it tells the node nothing about a note.
func (api *API) IsKnownNoteRoot(root common.Hash, at *rpc.BlockNumberOrHash) (bool, error) {
	v, err := api.stageBAt(at)
	if err != nil {
		return false, err
	}
	return v.l.IsKnownRoot(root)
}

// StageBRecord is the record a settlement kept of a key: what a wallet needs to apply the verdict of a seat (the leaf is a hash).
type StageBRecord struct {
	Index   hexutil.Uint64 `json:"index"`
	KeyHash common.Hash    `json:"keyHash"`
	Reward  *hexutil.Big   `json:"reward"`
	Rate    hexutil.Uint64 `json:"rate"`
}

// StageBRecords is a page of the records of the verdict list of a term.
type StageBRecords struct {
	StageBBlock
	JudgedCount hexutil.Uint64 `json:"judgedCount"`
	VerdictAcc  common.Hash    `json:"verdictAcc"`
	Term        hexutil.Uint64 `json:"term"`
	Count       hexutil.Uint64 `json:"count"`    // the keys in the list so far
	Complete    bool           `json:"complete"` // the list is closed (the term is judged)
	Root        *common.Hash   `json:"root"`     // the root of the closed list; null while it is not closed (a partial root is of no use)
	Records     []StageBRecord `json:"records"`
}

// GetVerdictRecords is the records of a term from an index, at most StageBMaxPage. A term which is not begun has none; a term which
// is judged next has the keys settled so far.
func (api *API) GetVerdictRecords(term, from, count uint64, at *rpc.BlockNumberOrHash) (*StageBRecords, error) {
	if count > StageBMaxPage {
		return nil, errBigPage
	}
	if term >= stageb.MaxTerms {
		return nil, errBadTerm
	}
	v, err := api.stageBAt(at)
	if err != nil {
		return nil, err
	}
	return v.records(term, from, count)
}

func (v *stageBView) records(term, from, count uint64) (*StageBRecords, error) {
	verd := v.l.Verdicts()
	judged, n := verd.JudgedCount(), verd.Count(term)
	out := &StageBRecords{StageBBlock: v.block(), JudgedCount: hexutil.Uint64(judged), VerdictAcc: v.l.VerdictAcc(),
		Term: hexutil.Uint64(term), Count: hexutil.Uint64(n), Complete: term < judged, Records: []StageBRecord{}}
	if out.Complete {
		r := verd.Root(term)
		root := common.Hash(r.Bytes())
		out.Root = &root
	}
	if from < n {
		end := n
		if count < n-from { // no overflow: n-from is positive here
			end = from + count
		}
		for i := from; i < end; i++ {
			rec, ok := verd.Record(term, i)
			if !ok {
				return nil, fmt.Errorf("zbft: the list of the term %d has no record for the key %d", term, i)
			}
			out.Records = append(out.Records, StageBRecord{Index: hexutil.Uint64(i), KeyHash: common.Hash(rec.KeyHash.Bytes()),
				Reward: (*hexutil.Big)(rec.Reward), Rate: hexutil.Uint64(rec.Rate)})
		}
	}
	return out, nil
}

// StageBRoots is a page of the roots of the closed verdict lists: the leaves of the accumulator.
type StageBRoots struct {
	StageBBlock
	JudgedCount hexutil.Uint64 `json:"judgedCount"`
	VerdictAcc  common.Hash    `json:"verdictAcc"`
	From        hexutil.Uint64 `json:"from"`
	Roots       []common.Hash  `json:"roots"`
}

// GetVerdictRoots is the roots of the closed lists from a term, at most StageBMaxPage (the terms below the judged count have one).
func (api *API) GetVerdictRoots(from, count uint64, at *rpc.BlockNumberOrHash) (*StageBRoots, error) {
	if count > StageBMaxPage {
		return nil, errBigPage
	}
	v, err := api.stageBAt(at)
	if err != nil {
		return nil, err
	}
	return v.roots(from, count), nil
}

func (v *stageBView) roots(from, count uint64) *StageBRoots {
	verd := v.l.Verdicts()
	judged := verd.JudgedCount()
	out := &StageBRoots{StageBBlock: v.block(), JudgedCount: hexutil.Uint64(judged), VerdictAcc: v.l.VerdictAcc(), From: hexutil.Uint64(from), Roots: []common.Hash{}}
	for t := from; t < judged && t-from < count; t++ {
		r := verd.Root(t)
		out.Roots = append(out.Roots, common.Hash(r.Bytes()))
	}
	return out
}

func zeroIfNil(v *big.Int) *big.Int {
	if v == nil {
		return new(big.Int)
	}
	return v
}
