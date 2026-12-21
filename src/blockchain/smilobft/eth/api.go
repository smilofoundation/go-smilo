// Copyright 2015 The go-ethereum Authors
// This file is part of the go-ethereum library.
//
// The go-ethereum library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-ethereum library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-ethereum library. If not, see <http://www.gnu.org/licenses/>.

package eth

import (
	"fmt"
	"reflect"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"go-smilo/src/blockchain/smilobft/contracts/autonity_tendermint_0130"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/rpc"
)

// EthereumAPI provides an API to access Ethereum full node-related information.
type EthereumAPI struct {
	e *Smilo
}

// NewEthereumAPI creates a new Ethereum protocol API for full nodes.
func NewEthereumAPI(e *Smilo) *EthereumAPI {
	return &EthereumAPI{e}
}

// Etherbase is the address that mining rewards will be sent to.
func (api *EthereumAPI) Etherbase() (common.Address, error) {
	return api.e.Etherbase()
}

// Coinbase is the address that mining rewards will be sent to (alias for Etherbase).
func (api *EthereumAPI) Coinbase() (common.Address, error) {
	return api.Etherbase()
}

// Quorum
// StorageRoot returns the storage root of an account on the the given (optional) block height.
// If block number is not given the latest block is used.
func (s *EthereumAPI) StorageRoot(addr common.Address, blockNr *rpc.BlockNumber) (common.Hash, error) {
	var (
		pub, priv *state.StateDB
		err       error
	)

	if blockNr == nil || blockNr.Int64() == rpc.LatestBlockNumber.Int64() {
		pub, priv, err = s.e.blockchain.State()
	} else {
		if ch := s.e.blockchain.GetHeaderByNumber(uint64(blockNr.Int64())); ch != nil {
			pub, priv, err = s.e.blockchain.StateAtHeader(ch)
		} else {
			return common.Hash{}, fmt.Errorf("invalid block number")
		}
	}

	if err != nil {
		return common.Hash{}, err
	}

	if priv.Exist(addr) {
		return priv.GetStorageRoot(addr)
	}
	return pub.GetStorageRoot(addr)
}

// Hashrate returns the POW hashrate.
func (api *EthereumAPI) Hashrate() hexutil.Uint64 {
	return hexutil.Uint64(api.e.Miner().HashRate())
}

// Mining returns an indication if this node is currently mining.
func (api *EthereumAPI) Mining() bool {
	return api.e.IsMining()
}

// AutonityContractAPI implements rpc.Methods to expose view functions of the
// autonity contract through the rpc api. Note, although it looks like this
// struct would be better defined in the rpc package or in the autonity
// package, circular dependencies make it infeasible.
type AutonityContractAPI struct {
	calls map[string]reflect.Value
}

// NewAutonityContractAPI builds a map of function name to method representing
// the view functions of the autonity contract, the map is then used as the
// return value for AllMethods. The methods are dynamically generated from the
// autonity contract ABI and assume that they are called with an instance of
// AutonityContractAPI as their method receiver, even though the functions
// themselves make no use of the method receiver. This design is required to be
// able to fit into the current approach taken for registering rpc services.
// See rpc.Server.RegisterName().
func NewAutonityContractAPI(bc *core.BlockChain, ac *autonity_tendermint_0130.ProtocolContracts) *AutonityContractAPI {
	var contractABI = ac.ABI()
	var contractViewMethods = make(map[string]reflect.Value)

	for n, m := range contractABI.Methods {
		functionName := n
		// Only expose read-only functions: view and pure.
		if m.IsConstant() {
			// The RPC service expect the first argument of an API method to be the receiver object.
			inArgs := []reflect.Type{reflect.TypeOf(&AutonityContractAPI{})}
			inArgs = append(inArgs, m.Inputs.Types()...)
			sig := reflect.FuncOf(inArgs, []reflect.Type{
				reflect.TypeOf((*interface{})(nil)).Elem(),
				reflect.TypeOf((*error)(nil)).Elem(),
			}, false)

			contractViewMethods[functionName] = reflect.MakeFunc(sig,
				func(args []reflect.Value) []reflect.Value {
					// makereturn converts the return types to reflect.Value
					makereturn := func(res interface{}, err error) []reflect.Value {
						return []reflect.Value{reflect.ValueOf(&res).Elem(), reflect.ValueOf(&err).Elem()}
					}
					header := bc.CurrentBlock()
					stateDB, _, err := bc.StateAt(header.Root)
					if err != nil {
						return makereturn(nil, err)
					}
					var iargs []interface{}
					// args[0] is the reflect.Value of *AutonityContractAPI.
					for i, arg := range args[1:] {
						// If the argument is a pointer it is then an optional parameter for the RPC handler. The
						// json unmarshalling function set it to nil if the argument isn't set in the RPC call.
						// There are no optional parameters for the Autonity contract methods. Solidity doesn't
						// even support them and the packing function will crash if nil is passed.
						if arg.Kind() == reflect.Ptr && arg.IsNil() {
							return makereturn(nil, fmt.Errorf("missing value for required argument %d", i))
						}
						iargs = append(iargs, arg.Interface())
					}

					// Pack the arguments call the function and then unpack the result and return it.
					packedArgs, err := contractABI.Pack(functionName, iargs...)
					if err != nil {
						return makereturn(nil, err)
					}
					packedResult, err := ac.CallContractFunc(stateDB, header, packedArgs)
					if err != nil {
						return makereturn(nil, err)
					}
					result, err := contractABI.Methods[functionName].Outputs.UnpackValues(packedResult)

					// If the result slice contains only one element then just return the element.
					if len(result) == 1 {
						return makereturn(result[0], err)
					}
					return makereturn(result, err)
				})
		}
	}
	return &AutonityContractAPI{calls: contractViewMethods}
}

func (a *AutonityContractAPI) AllMethods() map[string]reflect.Value {
	return a.calls
}
