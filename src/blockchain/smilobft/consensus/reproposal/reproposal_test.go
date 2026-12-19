package reproposal

import (
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/trie"
)

// proposal is a block as a proposer of the form makes it: no seals, round zero.
func proposal(t *testing.T, digest common.Hash, withdrawals types.Withdrawals) *types.Block {
	header := &types.Header{Number: big.NewInt(7), Difficulty: big.NewInt(1), MixDigest: digest, GasLimit: 100000}
	if digest == types.HotStuffBLSDigest {
		require.NoError(t, types.SetBLSExtra(header, &types.BLSExtra{Validators: []common.Address{{1}}, Signature: []byte{}, Signers: []byte{}}))
	} else {
		require.NoError(t, types.SetQBFTExtra(header, &types.QBFTExtra{Validators: []common.Address{{1}}, CommittedSeal: [][]byte{}}))
	}
	tx := types.NewTransaction(0, common.Address{2}, big.NewInt(1), 21000, big.NewInt(1), nil)
	header.TxHash = types.DeriveSha(types.Transactions{tx}, trie.NewStackTrie(nil))
	header.UncleHash = types.EmptyUncleHash
	if withdrawals != nil {
		hash := types.DeriveSha(withdrawals, trie.NewStackTrie(nil))
		header.WithdrawalsHash = &hash
	}
	return types.NewBlockWithHeader(header).WithBody(types.Body{Transactions: types.Transactions{tx}, Withdrawals: withdrawals})
}

// seal changes what the hash of the block says nothing about.
func seal(t *testing.T, block *types.Block, seals int, round uint32) *types.Block {
	header := block.Header()
	if header.MixDigest == types.HotStuffBLSDigest {
		extra, err := types.ExtractBLSExtra(header)
		require.NoError(t, err)
		extra.Round = round
		if seals > 0 {
			extra.Signature, extra.Signers = make([]byte, 96), []byte{0x0f}
		}
		require.NoError(t, types.SetBLSExtra(header, extra))
	} else {
		extra, err := types.ExtractQBFTExtra(header)
		require.NoError(t, err)
		extra.Round = round
		for i := 0; i < seals; i++ {
			extra.CommittedSeal = append(extra.CommittedSeal, make([]byte, 65))
		}
		require.NoError(t, types.SetQBFTExtra(header, extra))
	}
	return block.WithSeal(header)
}

func TestSealsAndRoundAreEmptied(t *testing.T) {
	for name, digest := range map[string]common.Hash{"qbft": types.QBFTDigest, "hotstuff": types.HotStuffDigest, "hotstuff with BLS": types.HotStuffBLSDigest} {
		t.Run(name, func(t *testing.T) {
			block := proposal(t, digest, nil)
			for what, changed := range map[string]*types.Block{
				"nothing": block,
				"seals":   seal(t, block, 3, 0),
				"a round": seal(t, block, 0, 5),
				"both":    seal(t, block, 1, 9),
			} {
				require.Equal(t, block.Hash(), changed.Hash(), what)
				clean, err := Clean(changed)
				require.NoError(t, err, what)
				require.Equal(t, block.Header().Extra, clean.Header().Extra, what)
				require.Equal(t, block.Hash(), clean.Hash(), what)
				require.Len(t, clean.Transactions(), 1, what)
			}
		})
	}
}

func TestAnotherBodyIsRefused(t *testing.T) {
	block := proposal(t, types.QBFTDigest, nil)
	other := types.NewTransaction(1, common.Address{3}, big.NewInt(1), 21000, big.NewInt(1), nil)
	for what, body := range map[string]types.Body{
		"no transactions":      {},
		"another transaction":  {Transactions: types.Transactions{other}},
		"one transaction more": {Transactions: append(types.Transactions{other}, block.Transactions()...)},
		"an uncle":             {Transactions: block.Transactions(), Uncles: []*types.Header{{Number: big.NewInt(1)}}},
		"withdrawals":          {Transactions: block.Transactions(), Withdrawals: types.Withdrawals{}},
	} {
		changed := types.NewBlockWithHeader(block.Header()).WithBody(body)
		require.Equal(t, block.Hash(), changed.Hash(), what)
		_, err := Clean(changed)
		require.Equal(t, errBody, err, what)
	}

	// a block with withdrawals keeps them, and is refused without them or with others
	block = proposal(t, types.QBFTDigest, types.Withdrawals{{Index: 1, Amount: 2}})
	clean, err := Clean(block)
	require.NoError(t, err)
	require.Len(t, clean.Withdrawals(), 1)
	for what, withdrawals := range map[string]types.Withdrawals{"none": nil, "empty": {}, "others": {{Index: 1, Amount: 3}}} {
		changed := types.NewBlockWithHeader(block.Header()).WithBody(types.Body{Transactions: block.Transactions(), Withdrawals: withdrawals})
		_, err := Clean(changed)
		require.Equal(t, errBody, err, what)
	}
}

// A block holds its blob transactions without their sidecars, and no node imports one which has them. The root of the
// transactions is over what is in the block, so a proposer could name a root which includes one.
func TestBlobSidecarIsRefused(t *testing.T) {
	for what, sidecar := range map[string]*types.BlobTxSidecar{"without": nil, "with": {}} {
		tx := types.NewTx(&types.BlobTx{Gas: 21000, To: common.Address{2}, Sidecar: sidecar})
		header := &types.Header{Number: big.NewInt(7), UncleHash: types.EmptyUncleHash,
			TxHash: types.DeriveSha(types.Transactions{tx}, trie.NewStackTrie(nil))}
		err := CheckBody(types.NewBlockWithHeader(header).WithBody(types.Body{Transactions: types.Transactions{tx}}))
		if sidecar == nil {
			require.NoError(t, err, what)
		} else {
			require.Equal(t, errBody, err, what)
		}
	}
}

func TestUnreadableHeaderIsRefused(t *testing.T) {
	block := types.NewBlockWithHeader(&types.Header{Number: big.NewInt(1), MixDigest: types.QBFTDigest, Extra: []byte("junk")})
	_, err := Clean(block)
	require.Equal(t, errHeader, err)
}

// A block which only just fits a message could not be sent again with certificates: none above MaxProposalSize is taken.
func TestCheckSize(t *testing.T) {
	for _, c := range []struct {
		data int
		ok   bool
	}{{MaxProposalSize - 4096, true}, {MaxProposalSize, false}} {
		tx := types.NewTransaction(0, common.Address{1}, common.Big1, 21000, common.Big1, make([]byte, c.data))
		header := &types.Header{Number: common.Big1, Difficulty: common.Big1}
		block := types.NewBlock(header, &types.Body{Transactions: types.Transactions{tx}}, nil, trie.NewStackTrie(nil))
		assert.Equal(t, c.ok, CheckSize(block) == nil, "size %v", block.Size())
		assert.Equal(t, c.ok, CheckBody(block) == nil, "body, size %v", block.Size())
	}
}

// The delay of a proposal of the future is never one in the past, whatever time its proposer wrote.
func TestFutureDelay(t *testing.T) {
	now := time.Unix(1000, 0)
	for at, want := range map[uint64]time.Duration{1001: time.Second, 1000: 0, 990: -10 * time.Second} {
		if got := FutureDelay(at, now); got != want {
			t.Errorf("time %d: %v, want %v", at, got, want)
		}
	}
	for _, at := range []uint64{1 << 40, 1<<63 - 1, 1 << 63, 1<<64 - 1} {
		if got := FutureDelay(at, now); got < 24*365*time.Hour {
			t.Errorf("time %d: %v", at, got)
		}
	}
}
