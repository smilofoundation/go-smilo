package backend

import (
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
)

var errNoOracle = errors.New("zbft: the chain has no oracle")

// PriceInfo is the price of a symbol in the last closed round of the oracle.
type PriceInfo struct {
	Symbol  string       `json:"symbol"`
	Round   uint64       `json:"round"`   // the round of the price (0: no round has closed)
	Price   *hexutil.Big `json:"price"`   // 18 decimals as the voters report it
	Time    uint64       `json:"time"`    // the time of the block which closed the round
	Success bool         `json:"success"` // false: the round had no quorum and the price is the one of an earlier round
}

// GetPrice is the price of a symbol of the oracle in the last closed round, at the head.
func (api *API) GetPrice(symbol string) (*PriceInfo, error) {
	p := api.tendermint.stakingParams()
	if !p.OracleOn() {
		return nil, errNoOracle
	}
	db, err := api.headState()
	if err != nil {
		return nil, err
	}
	pi, err := staking.Price(db, p, symbol)
	if err != nil {
		return nil, err
	}
	return &PriceInfo{Symbol: symbol, Round: pi.Round, Price: (*hexutil.Big)(pi.Price), Time: pi.Time, Success: pi.Success}, nil
}

// OracleInfo is the oracle at the head.
type OracleInfo struct {
	Symbols    []string `json:"symbols"`
	VotePeriod uint64   `json:"votePeriod"`
	Closed     uint64   `json:"closedRound"` // the last closed round
	Round      uint64   `json:"round"`       // the round of the next block
	Votes      uint64   `json:"votes"`       // the votes of that round so far
	MaxVoters  uint64   `json:"maxVoters"`
	Closes     uint64   `json:"closesAtBlock"` // the block which closes the round
}

// GetOracle is the state of the oracle at the head.
func (api *API) GetOracle() (*OracleInfo, error) {
	p := api.tendermint.stakingParams()
	if !p.OracleOn() {
		return nil, errNoOracle
	}
	head := api.tendermint.blockchain.CurrentBlock() // one header for the state and the height: a block between two reads is not mixed in
	db, _, err := api.tendermint.blockchain.StateAt(head.Root)
	if err != nil {
		return nil, err
	}
	next := head.Number.Uint64() + 1
	r := p.OracleRound(next)
	return &OracleInfo{Symbols: p.Oracle.Symbols, VotePeriod: p.Oracle.VotePeriod, Closed: staking.OracleHead(db), Round: r,
		Votes: staking.OracleVotes(db, r), MaxVoters: p.Oracle.MaxVoters, Closes: r * p.Oracle.VotePeriod}, nil
}

// OracleVoterInfo is the record of a voter.
type OracleVoterInfo struct {
	Round       uint64       `json:"round"`       // the last round it voted in
	CommitSeats uint64       `json:"commitSeats"` // its seats when it committed
	RevealSeats uint64       `json:"revealSeats"` // the seats which count for its last reveal
	Missed      uint64       `json:"missed"`      // the missed reveals of the window
	ReportRound uint64       `json:"reportRound"` // the round of its last reveal
	Commit      common.Hash  `json:"commit"`
	Score       *hexutil.Big `json:"score"` // its score in the term of the next block, not paid yet
}

// GetOracleVoter is the record of a staker as a voter of the oracle.
func (api *API) GetOracleVoter(staker common.Address) (*OracleVoterInfo, error) {
	p := api.tendermint.stakingParams()
	if !p.OracleOn() {
		return nil, errNoOracle
	}
	head := api.tendermint.blockchain.CurrentBlock()
	db, _, err := api.tendermint.blockchain.StateAt(head.Root)
	if err != nil {
		return nil, err
	}
	v := staking.OracleVoter(db, staker)
	term := p.TermOf(head.Number.Uint64() + 1)
	return &OracleVoterInfo{Round: v.Round, CommitSeats: v.CommitSeats, RevealSeats: v.RevealSeats, Missed: v.Missed, ReportRound: v.ReportRound,
		Commit: v.Commit, Score: (*hexutil.Big)(staking.OracleScore(db, term, staker))}, nil
}
