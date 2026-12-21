package backend

import (
	"crypto/ecdsa"
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/reproposal/reproposaltest"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// On a chain with "receiptsLimitBlock" a validator does not prepare a block whose receipts are too large for a node which syncs, though it is right otherwise.
func TestVerifyProposalRefusesLargeReceipts(t *testing.T) {
	key, _ := crypto.GenerateKey()
	for _, limited := range []bool{false, true} {
		testVerifyProposalLargeReceipts(t, key, limited)
	}
}

func testVerifyProposalLargeReceipts(t *testing.T, key *ecdsa.PrivateKey, limited bool) {
	blockchain, backend := newBlockChainWithGenesis(1, func(genesis *core.Genesis) {
		config := *genesis.Config // shared by the tests
		if limited {
			config.ReceiptsLimitBlock = new(big.Int)
		}
		genesis.Config = &config
		genesis.Alloc[crypto.PubkeyToAddress(key.PublicKey)] = core.GenesisAccount{Balance: new(big.Int).Lsh(common.Big1, 100)}
		genesis.GasLimit = 2 * reproposaltest.LogGas
	})

	proposal := func(times byte) *types.Block {
		parent := blockchain.Genesis()
		header := makeHeader(parent, nil)
		header.GasLimit = parent.GasLimit()
		require.NoError(t, backend.Prepare(blockchain, header))
		state, txs, receipts, err := reproposaltest.Execute(blockchain, header, parent.Header(), key, times)
		require.NoError(t, err)
		block, err := backend.Finalize(blockchain, header, state, txs, nil, receipts, nil)
		require.NoError(t, err)
		block, err = backend.AddSeal(block)
		require.NoError(t, err)
		return block
	}
	_, err := backend.VerifyProposal(proposal(10))
	require.NoError(t, err, "a block with 1.3 MiB of receipts")
	_, err = backend.VerifyProposal(proposal(100))
	if !limited {
		require.NoError(t, err, "without the rule a block with 12.5 MiB of receipts is as good as any")
		return
	}
	require.True(t, errors.Is(err, core.ErrReceiptsTooLarge), "a block with 12.5 MiB of receipts: %v", err)
}
