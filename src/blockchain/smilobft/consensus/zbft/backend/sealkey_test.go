package backend

import (
	"crypto/ecdsa"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// The block of the first height of a term is signed with the key of that term, whatever key the node is on when the miner signs it: the
// miner does not wait for the core, which takes the new keys when it starts the height.
func TestSealKeyIsTheKeyOfTheTermOfTheBlock(t *testing.T) {
	chain, engine := newBlockChain(1)
	defer chain.Stop()
	// the terms are switched on in the config the chain and the engine read (the genesis of a chain with terms needs the stakers and
	// their keys, which this test does not use)
	chain.Config().ZBFT.TermLength = 5
	engine.zbft = chain.Config().ZBFT
	require.True(t, engine.zbft.Terms())
	next, err := crypto.GenerateKey()
	require.NoError(t, err)
	nextBLS, err := blst.RandKey()
	require.NoError(t, err)
	engine.SetTermKey(1, next, nextBLS)
	first := engine.nodeKey // the key of the term 0, which the node is on

	// the blocks 1 to 5 are the term 0, the block 6 is the first of the term 1
	require.Equal(t, first, engine.sealKeyOf(1))
	require.Equal(t, first, engine.sealKeyOf(5))
	require.Equal(t, next, engine.sealKeyOf(6), "the first block of the term 1 is signed with the key of the term 1 although the node has not rotated yet")
	require.Equal(t, next, engine.sealKeyOf(10))
	require.Equal(t, first, engine.nodeKey, "signing does not rotate the keys: the core does it, and takes its own address from it")
	require.Equal(t, first, engine.sealKeyOf(5)) // the block before the term is still the old key

	// a height of a term the node has no keys for is signed with the key it is on
	require.Equal(t, first, engine.sealKeyOf(11))

	// the sealed header is signed by that key
	for number, want := range map[uint64]*ecdsa.PrivateKey{1: first, 5: first, 6: next, 7: next} {
		sealed, err := engine.AddSeal(types.NewBlockWithHeader(&types.Header{Number: new(big.Int).SetUint64(number), Difficulty: big.NewInt(1), Extra: []byte{}, MixDigest: types.ZBFTDigest}))
		require.NoError(t, err)
		signer, err := types.ECRecover(sealed.Header())
		require.NoError(t, err)
		require.Equal(t, crypto.PubkeyToAddress(want.PublicKey), signer, "block %d", number)
	}
}
