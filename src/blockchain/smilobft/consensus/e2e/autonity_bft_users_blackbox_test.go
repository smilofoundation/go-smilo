//go:build linux
// +build linux

package e2e

import (
	"context"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethclient"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

// The users of the Autonity contract which are no validators (a stake holder, a participant) are no validators of the chain: a network
// of one validator and two other users makes blocks, and the validators of the genesis block and of the engine are the validator
// alone. Before (#304) the genesis made every user a validator and the chain waited for votes of nodes which do not exist.
func TestAutonityBFTUsersWhichAreNoValidators(t *testing.T) {
	for _, engine := range []struct{ name, module string }{{"istanbul", "istanbul"}, {"sportdao", "smilobftdao"}} {
		engine := engine
		t.Run(engine.name, func(t *testing.T) {
			nw := newNetworkOf(t, 1)
			others := func(config map[string]interface{}) {
				contract := config["autonityContract"].(map[string]interface{})
				users := contract["users"].([]map[string]interface{})
				ports := freePorts(t, 2) // the node dials the enodes of the users: they are ports of nobody else
				for i, kind := range []string{"stakeholder", "participant"} {
					key, err := crypto.GenerateKey()
					require.NoError(t, err)
					url := enode.NewV4(&key.PublicKey, []byte{127, 0, 0, 1}, ports[i], ports[i]).URLv4()
					user := map[string]interface{}{"enode": url, "type": kind}
					if kind == "stakeholder" {
						user["stake"] = 100
					}
					users = append(users, user)
				}
				contract["users"] = users
			}
			genesis := writeAutonityBFTGenesis(t, nw.dir, engine.name, nw.nodes, others)
			nw.startValidators(genesis, "eth,net,web3,personal,admin,"+engine.module)
			waitForBlockWithin(t, nw.nodes, 5, 2*time.Minute)

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			header, err := ethclient.NewClient(nw.nodes[0].client).HeaderByNumber(ctx, big.NewInt(0))
			require.NoError(t, err)
			extra, err := types.ExtractBFTHeaderExtra(header)
			require.NoError(t, err)
			require.Equal(t, []common.Address{nw.nodes[0].address}, extra.Validators, "the validators of the genesis block")

			// the validators of the engine: block 1 has the ones of the genesis block, block 3 the ones of the contract
			for _, number := range []string{"0x1", "0x3"} {
				var validators []common.Address
				require.NoError(t, nw.nodes[0].client.Call(&validators, engine.module+"_getValidators", number))
				require.Equal(t, []common.Address{nw.nodes[0].address}, validators, "the validators of the engine at block %s", number)
			}
		})
	}
}
