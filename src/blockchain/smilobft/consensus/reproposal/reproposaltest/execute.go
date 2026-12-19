package reproposaltest

import (
	"crypto/ecdsa"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
)

// Execute runs LogTx of the key on the state of the parent, for a block with the header. The caller finalizes the block with
// its engine.
func Execute(bc *core.BlockChain, header *types.Header, parentRoot common.Hash, key *ecdsa.PrivateKey, times byte) (*state.StateDB, types.Transactions, types.Receipts, error) {
	statedb, private, err := bc.StateAt(parentRoot)
	if err != nil {
		return nil, nil, nil, err
	}
	price := new(big.Int)
	if header.BaseFee != nil {
		price.Set(header.BaseFee)
	}
	nonce := statedb.GetNonce(crypto.PubkeyToAddress(key.PublicKey))
	tx, err := types.SignTx(LogTx(nonce, times, price), types.LatestSigner(bc.Config()), key)
	if err != nil {
		return nil, nil, nil, err
	}
	statedb.SetTxContext(tx.Hash(), 0)
	receipt, _, err := core.ApplyTransaction(bc.Config(), bc, nil, new(core.GasPool).AddGas(header.GasLimit), statedb, private, header, tx, &header.GasUsed, vm.Config{})
	if err != nil {
		return nil, nil, nil, err
	}
	return statedb, types.Transactions{tx}, types.Receipts{receipt}, nil
}
