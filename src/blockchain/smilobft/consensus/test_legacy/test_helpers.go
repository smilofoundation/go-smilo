package test_legacy

import (
	"crypto/ecdsa"
	"crypto/rand"
	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"io/ioutil"
	"math/big"
	"net"
	"sync"

	"github.com/ethereum/go-ethereum/log"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/math"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/event"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/config"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/eth"
	"go-smilo/src/blockchain/smilobft/eth/downloader"
	"go-smilo/src/blockchain/smilobft/node"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
)

type networkRate struct {
	in  int64
	out int64
}

type testNode struct {
	isRunning      bool
	isInited       bool
	wasStopped     bool //fixme should be removed
	privateKey     *ecdsa.PrivateKey
	address        string
	port           int
	url            string
	listener       net.Listener
	node           *node.Node
	rebuild        func() (*node.Node, *eth.Smilo, error) // makes the node again: a stopped node can not start
	enode          *enode.Node
	service        *eth.Smilo
	eventChan      chan core.ChainEvent
	subscription   event.Subscription
	transactions   map[common.Hash]struct{}
	transactionsMu sync.Mutex
	blocks         map[uint64]block
	lastBlock      uint64
	txsSendCount   *int64
	txsChainCount  map[uint64]int64
}

type block struct {
	hash common.Hash
	txs  int
}

func sendTx(service *eth.Smilo, key *ecdsa.PrivateKey, fromAddr common.Address, toAddr common.Address, transactionGenerator func(nonce uint64, toAddr common.Address, key *ecdsa.PrivateKey) (*types.Transaction, error)) (*types.Transaction, error) {
	nonce := service.TxPool().Nonce(fromAddr)

	var tx *types.Transaction
	var err error

	for stop := 10; stop > 0; stop-- {
		tx, err = transactionGenerator(nonce, toAddr, key)
		if err != nil {
			nonce++
			continue
		}
		err = service.TxPool().AddLocal(tx)
		if err == nil {
			break
		}
		nonce++

	}
	if err != nil {
		return nil, err
	}
	return tx, nil
}

//func sendTx(service *eth.Smilo, fromValidator *ecdsa.PrivateKey, fromAddr common.Address, toAddr common.Address) (*types.Transaction, error) {
//	nonce := service.TxPool().Nonce(fromAddr)
//
//	tx, err := txWithNonce(fromAddr, nonce, toAddr, fromValidator, service)
//	if err != nil {
//		return txWithNonce(fromAddr, nonce+1, toAddr, fromValidator, service)
//	}
//	return tx, nil
//}

func generateRandomTx(nonce uint64, toAddr common.Address, key *ecdsa.PrivateKey) (*types.Transaction, error) {
	randEth, err := rand.Int(rand.Reader, big.NewInt(10000000))
	if err != nil {
		return nil, err
	}

	return types.SignTx(
		types.NewTransaction(
			nonce,
			toAddr,
			big.NewInt(1),
			210000000,
			big.NewInt(100000000000+int64(randEth.Uint64())),
			nil,
		),
		types.HomesteadSigner{}, key)
}

func makeGenesis(validators []*testNode) *core.Genesis {
	// generate genesis block
	genesis := core.DefaultGenesisBlock()
	genesis.ExtraData = nil
	genesis.GasLimit = math.MaxUint64 - 1
	genesis.GasUsed = 0
	genesis.Difficulty = big.NewInt(1)
	genesis.Timestamp = 0
	genesis.Nonce = 0
	genesis.Mixhash = types.TendermintDigest

	genesis.Config = params.SmiloTestChainConfig
	genesis.Config.Tendermint = &params.TendermintConfig{}
	genesis.Config.Ethash = nil
	genesis.Config.AutonityContractConfig = &params.AutonityContractGenesis{}

	genesis.Alloc = core.GenesisAlloc{}
	for _, validator := range validators {
		genesis.Alloc[crypto.PubkeyToAddress(validator.privateKey.PublicKey)] = core.GenesisAccount{
			Balance: new(big.Int).Exp(big.NewInt(2), big.NewInt(128), nil),
		}
	}

	validatorsAddresses := make([]common.Address, len(validators))
	for i, validator := range validators {
		validatorsAddresses[i] = crypto.PubkeyToAddress(validator.privateKey.PublicKey)
	}

	enodes := make([]string, len(validators))
	for i, validator := range validators {
		enodes[i] = validator.url
	}

	users := make([]params.User, len(validators))
	for i := range validators {
		addr := validatorsAddresses[i]
		users[i] = params.User{
			Address: &addr,
			Enode:   enodes[i],
			Type:    params.UserValidator,
			Stake:   100,
		}
	}
	//generate one sh
	shKey, err := crypto.GenerateKey()
	if err != nil {
		log.Error("Make genesis error", "err", err)
	}
	addr := crypto.PubkeyToAddress(shKey.PublicKey)
	users = append(users, params.User{
		Address: &addr,
		// the autonity contract requires an enode for every user
		Enode: enode.NewV4(&shKey.PublicKey, net.ParseIP("127.0.0.1"), 30303, 30303).URLv4(),
		Type:  params.UserStakeHolder,
		Stake: 200,
	})
	genesis.Config.AutonityContractConfig.Users = users
	err = genesis.Config.AutonityContractConfig.Prepare(params.AutonityVersionTendermint)
	if err != nil {
		panic(err)
	}

	err = genesis.SetBFT()
	if err != nil {
		panic(err)
	}

	return genesis
}

// makeValidator makes a node, and says how to make it again on the same data: a node can not be
// started again after it was stopped, as a process which starts again does not.
func makeValidator(genesis *core.Genesis, nodekey *ecdsa.PrivateKey, listenAddr string, inRate, outRate int64, cons func(basic consensus.Engine) consensus.Engine) (*node.Node, *eth.Smilo, func() (*node.Node, *eth.Smilo, error), error) {
	datadir, err := ioutil.TempDir("", "")
	if err != nil {
		return nil, nil, nil, err
	}
	rebuild := func() (*node.Node, *eth.Smilo, error) {
		return buildValidator(datadir, genesis, nodekey, listenAddr, inRate, outRate, cons)
	}
	stack, service, err := rebuild()
	return stack, service, rebuild, err
}

func buildValidator(datadir string, genesis *core.Genesis, nodekey *ecdsa.PrivateKey, listenAddr string, inRate, outRate int64, cons func(basic consensus.Engine) consensus.Engine) (*node.Node, *eth.Smilo, error) {
	// Define the basic configurations for the Ethereum node

	if listenAddr == "" {
		listenAddr = "0.0.0.0:0"
	}

	configNode := &node.Config{
		Name:    "geth",
		Version: params.Version,
		DataDir: datadir,
		P2P: p2p.Config{
			ListenAddr:  listenAddr,
			NoDiscovery: true,
			MaxPeers:    25,
			PrivateKey:  nodekey,
		},
		NoUSB: true,
	}

	if inRate != 0 || outRate != 0 {
		configNode.P2P.IsRated = true
		configNode.P2P.InRate = inRate
		configNode.P2P.OutRate = outRate
	}

	// Start the node and configure a full Ethereum node on it
	stack, err := node.New(configNode)
	if err != nil {
		return nil, nil, err
	}
	config := &eth.Config{
		Genesis:         genesis,
		NetworkId:       genesis.Config.ChainID.Uint64(),
		SyncMode:        downloader.FullSync,
		DatabaseCache:   256,
		DatabaseHandles: 256,
		TxPool:          core.DefaultTxPoolConfig,
		Tendermint:      *config.DefaultConfig(),
	}
	config.Ethash.PowMode = ethash.ModeFake
	ethService, err := eth.New(stack, config, cons)
	if err != nil {
		return nil, nil, err
	}

	// Start the node and return if successful
	return stack, ethService, nil
}
