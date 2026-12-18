package src

import (
	"math/big"
	"os"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/autcrypto"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// The entries the tool makes are accepted by the genesis of a ZBFT chain (which checks every proof of possession and every signature), for a
// chain without terms and for a chain with terms; an entry made for another chain is refused.
func TestStakerEntriesMakeAGenesis(t *testing.T) {
	for _, terms := range []bool{false, true} {
		dir := t.TempDir()
		chain := big.NewInt(4242)
		var list []params.ZBFTStaker
		for i := 0; i < 4; i++ {
			nodeKey, bls, err := autcrypto.GenAutonityKeys()
			require.NoError(t, err)
			keys := filepath.Join(dir, "keys"+string(rune('a'+i)))
			require.NoError(t, autcrypto.SaveAutonityKeys(keys, nodeKey, bls))
			seal, err := crypto.GenerateKey()
			require.NoError(t, err)
			sealFile := filepath.Join(dir, "seal"+string(rune('a'+i)))
			require.NoError(t, crypto.SaveECDSA(sealFile, seal))
			staker := common.BigToAddress(big.NewInt(int64(100 + i)))
			entry, secret, err := StakerEntry(chain, staker, uint64(i+1), keys, sealFile, terms)
			require.NoError(t, err)
			require.Equal(t, terms, secret != nil, "the BLS secret of the staker is returned for a chain with terms only")
			require.Equal(t, terms, len(entry.TermKeys) == 1)
			if terms {
				require.NotEqual(t, bls.PublicKey().Marshal(), []byte(entry.ConsensusKey), "the staker has a key of its own")
				require.Equal(t, bls.PublicKey().Marshal(), []byte(entry.TermKeys[0].BLS), "the key of the node is the key of the term 0")
			} else {
				require.Equal(t, bls.PublicKey().Marshal(), []byte(entry.ConsensusKey))
			}
			list = append(list, *entry)
		}
		cfg := func(chainID int64, stakers []params.ZBFTStaker) *params.ChainConfig {
			z := &params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: 100, SeatSize: big.NewInt(1000), UnbondingPeriod: 10, Stakers: stakers}
			if terms {
				z.TermLength, z.TermFreeze = 1000, 200
			}
			return &params.ChainConfig{ChainID: big.NewInt(chainID), HomesteadBlock: big.NewInt(0), EIP150Block: big.NewInt(0), EIP155Block: big.NewInt(0),
				EIP158Block: big.NewInt(0), ByzantiumBlock: big.NewInt(0), ConstantinopleBlock: big.NewInt(0), PetersburgBlock: big.NewInt(0), ZBFT: z}
		}
		commit := func(c *params.ChainConfig) error {
			db := rawdb.NewMemoryDatabase()
			_, err := (&core.Genesis{Config: c, GasLimit: 30_000_000, Alloc: types.GenesisAlloc{}}).Commit(db, triedb.NewDatabase(db, triedb.HashDefaults))
			return err
		}
		require.NoError(t, commit(cfg(4242, list)), "terms=%v", terms)
		require.Error(t, commit(cfg(4243, list)), "terms=%v: the proofs are for the chain 4242", terms)
		bad := append([]params.ZBFTStaker(nil), list...)
		bad[0].Address = common.HexToAddress("0xdead")
		require.Error(t, commit(cfg(4242, bad)), "terms=%v: the proof is for the address of the staker", terms)
	}
}

func TestStakerEntryRefusesWhatIsMissing(t *testing.T) {
	dir := t.TempDir()
	nodeKey, bls, err := autcrypto.GenAutonityKeys()
	require.NoError(t, err)
	keys := filepath.Join(dir, "keys")
	require.NoError(t, autcrypto.SaveAutonityKeys(keys, nodeKey, bls))
	_, _, err = StakerEntry(big.NewInt(1), common.Address{1}, 0, keys, "", false)
	require.Error(t, err, "no seat")
	_, _, err = StakerEntry(big.NewInt(1), common.Address{1}, 1, filepath.Join(dir, "none"), "", false)
	require.Error(t, err, "no keys file")
	_, _, err = StakerEntry(big.NewInt(1), common.Address{1}, 1, keys, filepath.Join(dir, "none"), true)
	require.Error(t, err, "terms need the seal key file")
	_, err = os.Stat(filepath.Join(dir, "none"))
	require.True(t, os.IsNotExist(err))
}
