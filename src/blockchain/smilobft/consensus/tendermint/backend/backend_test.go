package backend

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/accounts/abi"
	"go-smilo/src/blockchain/smilobft/cmn/fixsizecache"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/config"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/interfaces"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
)

var (
	testAddress = common.HexToAddress("0x70524d664ffe731100208a0154e556f9bb679ae6")
	testKey, _  = blst.RandKey()
	testSigner  = func(data common.Hash) blst.Signature {
		signature := testKey.Sign(data[:])
		return signature
	}
	testCommitteeMember = &types.CommitteeMember{Address: testAddress, VotingPower: common.Big1, ConsensusKeyBytes: testKey.PublicKey().Marshal(), ConsensusKey: testKey.PublicKey(), Index: 0}
	testSignatureBytes  = common.Hex2Bytes("8ff38c5915e56029ace231f12e6911587fac4b5618077f3dfe8068138ff1dc7a7ea45a5e0d6a51747cc5f4d990c9d4de1242f4efa93d8165936bfe111f86aaafeea5eda0c38fa3dc2f854576dde63214d7438ea398e48072bc6a0c8e6c2830ef")
	testSignature, _    = blst.SignatureFromBytes(testSignatureBytes)
)

func headerAndBlsKeys(committeeSize int) (*types.Header, []blst.SecretKey) {
	validators := make(types.Committee, committeeSize)
	secretKeys := make([]blst.SecretKey, committeeSize)

	for i := 0; i < committeeSize; i++ {
		privateKey, _ := crypto.GenerateKey()
		secretKey, _ := blst.RandKey()
		secretKeys[i] = secretKey
		committeeMember := types.CommitteeMember{
			Address:           crypto.PubkeyToAddress(privateKey.PublicKey),
			VotingPower:       new(big.Int).SetUint64(1),
			ConsensusKeyBytes: secretKey.PublicKey().Marshal(),
			ConsensusKey:      secretKey.PublicKey(),
			Index:             uint64(i),
		}
		validators[i] = committeeMember
	}

	header := &types.Header{
		Number:    new(big.Int).SetUint64(7),
		Committee: validators,
	}
	return header, secretKeys
}

func makeSigner(key blst.SecretKey) message.Signer {
	return func(h common.Hash) blst.Signature {
		return key.Sign(h[:])
	}
}

func TestAskSync(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	// We are testing for a Quorum Q of peers to be asked for sync.
	header, _ := headerAndBlsKeys(7) // N=7, F=2, Q=5
	validators := header.Committee
	addresses := make([]common.Address, 0, len(validators))
	peers := make(map[common.Address]consensus.Peer)
	counter := uint64(0)
	for _, val := range validators {
		addresses = append(addresses, val.Address)
		mockedPeer := consensus.NewMockPeer(ctrl)
		mockedPeer.EXPECT().Send(SyncNetworkMsg, gomock.Eq([]byte{})).Do(func(_, _ interface{}) {
			atomic.AddUint64(&counter, 1)
		}).MaxTimes(1)
		peers[val.Address] = mockedPeer
	}

	m := make([]common.Address, 0)
	m = append(m, addresses...)
	knownMessages := fixsizecache.New(499, 10, fixsizecache.HashKey)

	broadcaster := consensus.NewMockBroadcaster(ctrl)
	broadcaster.EXPECT().FindPeers(m).Return(peers)
	b := &Backend{
		knownMessages: knownMessages,
		gossiper:      NewGossiper(knownMessages, common.Address{}, log.New(), make(chan struct{})),
		logger:        log.New("backend", "test", "id", 0),
	}
	b.SetBroadcaster(broadcaster)
	b.AskSync(header)
	<-time.NewTimer(2 * time.Second).C
	if atomic.LoadUint64(&counter) != 5 {
		t.Fatalf("ask sync message transmission failure")
	}
}

func BenchmarkGossip(b *testing.B) {
	ctrl := gomock.NewController(b)
	defer ctrl.Finish()

	header, _ := headerAndBlsKeys(10)
	validators := header.Committee
	msgs := make([]*message.Prevote, 0)
	for i := 0; i < 1000; i++ {
		b := [32]byte{}
		rand.Read(b[:])
		msg := message.NewPrevote(1, 1, b, testSigner, testCommitteeMember, 10)
		msgs = append(msgs, msg)
	}

	broadcaster := consensus.NewMockBroadcaster(ctrl)
	for _, val := range validators {
		mockedPeer := consensus.NewMockPeer(ctrl)
		mockedPeer.EXPECT().SendRaw(gomock.Any(), gomock.Any()).AnyTimes()
		broadcaster.EXPECT().FindPeer(val.Address).Return(mockedPeer, true).AnyTimes()
		addressCache := fixsizecache.New(1997, 10, fixsizecache.HashKey)
		mockedPeer.EXPECT().Cache().Return(addressCache).AnyTimes()
	}

	knownMessages := fixsizecache.New(4997, 20, fixsizecache.HashKey)
	bk := &Backend{
		knownMessages: knownMessages,
		gossiper:      NewGossiper(knownMessages, common.Address{}, log.New(), make(chan struct{})),
	}
	bk.SetBroadcaster(broadcaster)

	b.ResetTimer()
	for n := 0; n < 1000; n++ {
		i := n % 1000
		//n := time.Now()
		bk.Gossip(validators, msgs[i])
		//b.Log("time in 1 gossip", time.Since(n).Nanoseconds())
	}
	b.Run("cache checks", func(b *testing.B) {
		b.ReportAllocs()
		for n := 0; n < b.N; n++ {
			i := n % 1000
			bk.Gossip(validators, msgs[i])
		}
	})
}

func TestGossip(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	csize := 5
	header, blsKeys := headerAndBlsKeys(csize)
	validators := header.Committee
	msg := message.NewPrevote(1, 1, common.Hash{}, makeSigner(blsKeys[0]), &validators[0], 5)

	addresses := make([]common.Address, 0, len(validators))
	peers := make(map[common.Address]consensus.Peer)
	counter := uint64(0)
	broadcaster := consensus.NewMockBroadcaster(ctrl)
	for i, val := range validators {
		addresses = append(addresses, val.Address)
		mockedPeer := consensus.NewMockPeer(ctrl)
		// Address n3 is supposed to already have this message
		if i == 3 {
			address3Cache := fixsizecache.New(11, 10, fixsizecache.HashKey)
			address3Cache.Add(msg.Hash(), true)
			mockedPeer.EXPECT().SendRaw(gomock.Any(), gomock.Any()).Times(0)
			mockedPeer.EXPECT().Cache().Return(address3Cache)
		} else {
			mockedPeer.EXPECT().SendRaw(gomock.Any(), gomock.Any()).Do(func(msgCode, data interface{}) {
				// We want to make sure the payload is correct AND that no other messages is sent.
				if msgCode == PrevoteNetworkMsg && reflect.DeepEqual(data, msg.Payload()) {
					atomic.AddUint64(&counter, 1)
				}
			}).Times(1)
			addressCache := fixsizecache.New(11, 10, fixsizecache.HashKey)
			mockedPeer.EXPECT().Cache().Return(addressCache).AnyTimes()
		}
		peers[val.Address] = mockedPeer
		broadcaster.EXPECT().FindPeer(val.Address).Return(peers[val.Address], true)
	}

	knownMessages := fixsizecache.New(499, 10, fixsizecache.HashKey)
	b := &Backend{
		knownMessages: knownMessages,
		gossiper:      NewGossiper(knownMessages, common.Address{}, log.New(), make(chan struct{})),
	}
	b.SetBroadcaster(broadcaster)

	b.Gossip(validators, msg)
	<-time.NewTimer(2 * time.Second).C
	if c := atomic.LoadUint64(&counter); c != 4 {
		t.Fatal("Gossip message transmission failure", "have", c, "want", 4)
	}
}

func TestVerifyProposal(t *testing.T) {
	blockchain, backend := newBlockChain(1)
	blocks := make([]*types.Block, 5)

	for i := range blocks {
		var parent *types.Block
		if i == 0 {
			parent = blockchain.Genesis()
		} else {
			parent = blocks[i-1]
		}

		block, errBlock := makeBlockWithoutSeal(blockchain, backend, parent)
		if errBlock != nil {
			t.Fatalf("could not create block %d, err=%s", i, errBlock)
		}
		block, err := backend.AddSeal(block)
		require.NoError(t, err)

		// We need to sleep to avoid verifying a block in the future
		time.Sleep(time.Duration(1) * time.Second)
		if _, err := backend.VerifyProposal(block); err != nil {
			t.Fatalf("could not verify block %d, err=%s", i, err)
		}

		// VerifyProposal does not need a quorum certificate, but InsertChain does
		committedSeal := backend.Sign(message.PrepareCommittedSeal(block.Hash(), 0, block.Number()))

		// Append quorum certificate into extra-data
		quorumCertificate := types.AggregateSignature{
			Signature: committedSeal.(*blst.BlsSignature),
			Signers:   types.NewSigners(len(parent.Header().Committee)),
		}
		quorumCertificate.Signers.Increment(&parent.Header().Committee[0])
		header := block.Header()
		if err := types.WriteQuorumCertificate(header, quorumCertificate); err != nil {
			t.Fatalf("could not write quorum certificate %d, err=%s", i, err)
		}
		block = block.WithSeal(header)

		if _, errW := blockchain.InsertChain(types.Blocks{block}); errW != nil {
			t.Fatalf("write block failure %d, err=%s", i, errW)
		}
		blocks[i] = block
	}

}

func TestHasBadProposal(t *testing.T) {
	t.Run("callback is not set, false returned", func(t *testing.T) {
		b := &Backend{}
		if b.HasBadProposal(common.HexToHash("0x01234567890")) {
			t.Fatalf("expected <false>, got <true>")
		}
	})

	t.Run("callback is set, true returned", func(t *testing.T) {
		b := &Backend{
			hasBadBlock: func(hash common.Hash) bool {
				return true
			},
		}
		if !b.HasBadProposal(common.HexToHash("0x01234567890")) {
			t.Fatalf("expected <true>, got <false>")
		}
	})
}

func TestSign(t *testing.T) {
	_, b := newBlockChain(4)
	data := common.HexToHash("0x12345")
	sig := b.Sign(data)

	//Check signature verification
	publicKey := b.consensusKey.PublicKey()
	valid := sig.Verify(publicKey, data.Bytes())
	require.True(t, valid)
}

func TestCommit(t *testing.T) {
	t.Run("Broadcaster is not set", func(t *testing.T) {
		chain, backend := newBlockChain(4)

		commitCh := make(chan *types.Block, 1)
		backend.commitCh = commitCh

		// signature is not verified when committing, therefore we can just insert a bogus sig
		quorumCertificate := types.AggregateSignature{Signature: testSignature.(*blst.BlsSignature), Signers: types.NewSigners(4)}
		quorumCertificate.Signers.Increment(&chain.Genesis().Header().Committee[0])

		// Case: it's a proposer, so the Backend.commit will receive channel result from Backend.Commit function
		testCases := []struct {
			expectedErr               error
			expectedQuorumCertificate types.AggregateSignature
			expectedBlock             func() *types.Block
		}{
			{
				// normal case
				nil,
				quorumCertificate,
				func() *types.Block {
					chain, engine := newBlockChain(1)
					block, err := makeBlockWithoutSeal(chain, engine, chain.Genesis())
					if err != nil {
						t.Fatal(err)
					}
					expectedBlock, _ := engine.AddSeal(block)
					return expectedBlock
				},
			},
			{
				// invalid signature
				types.ErrInvalidQuorumCertificate,
				types.AggregateSignature{Signature: nil, Signers: types.NewSigners(4)},
				func() *types.Block {
					chain, engine := newBlockChain(1)
					block, err := makeBlockWithoutSeal(chain, engine, chain.Genesis())
					if err != nil {
						t.Fatal(err)
					}
					expectedBlock, _ := engine.AddSeal(block)
					return expectedBlock
				},
			},
		}

		for _, test := range testCases {
			expBlock := test.expectedBlock()

			backend.proposedBlockHash = expBlock.Hash()
			if err := backend.Commit(expBlock, 0, test.expectedQuorumCertificate); err != nil {
				if err != test.expectedErr {
					t.Errorf("error mismatch: have %v, want %v", err, test.expectedErr)
				}
			}

			if test.expectedErr == nil {
				// to avoid race condition is occurred by goroutine
				select {
				case result := <-commitCh:
					if result.Hash() != expBlock.Hash() {
						t.Errorf("hash mismatch: have %v, want %v", result.Hash(), expBlock.Hash())
					}
				case <-time.After(10 * time.Second):
					t.Fatal("timeout")
				}
			}
		}
	})

	t.Run("Broadcaster is set", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		chain, engine := newBlockChain(1)
		block, err := makeBlockWithoutSeal(chain, engine, chain.Genesis())
		if err != nil {
			t.Fatal(err)
		}
		newBlock, err := engine.AddSeal(block)
		if err != nil {
			t.Fatal(err)
		}

		broadcaster := consensus.NewMockBroadcaster(ctrl)
		enqueuer := consensus.NewMockEnqueuer(ctrl)
		enqueuer.EXPECT().Enqueue(fetcherID, gomock.Any())

		gossiper := interfaces.NewMockGossiper(ctrl)
		gossiper.EXPECT().SetBroadcaster(broadcaster).Times(1)
		b := &Backend{
			Broadcaster: broadcaster,
			gossiper:    gossiper,
			logger:      log.New("backend", "test", "id", 0),
		}
		b.SetBroadcaster(broadcaster)
		b.SetEnqueuer(enqueuer)

		// signature is not verified when committing, therefore we can just insert a bogus sig
		quorumCertificate := types.AggregateSignature{Signature: testSignature.(*blst.BlsSignature), Signers: types.NewSigners(1)}
		quorumCertificate.Signers.Increment(&chain.Genesis().Header().Committee[0])

		err = b.Commit(newBlock, 0, quorumCertificate)
		if err != nil {
			t.Fatalf("expected <nil>, got %v", err)
		}
	})
}

func TestSyncPeer(t *testing.T) {
	t.Run("no Broadcaster set, nothing done", func(t *testing.T) {
		b := &Backend{}
		b.SyncPeer(common.HexToAddress("0x0123456789"))
	})

	t.Run("valid params given, messages sent", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		peerAddr1 := common.HexToAddress("0x0123456789")
		messages := []message.Msg{
			message.NewPrevote(7, 8, common.HexToHash("0x1227"), testSigner, testCommitteeMember, 1),
		}

		payload := messages[0].Payload()

		peer1Mock := consensus.NewMockPeer(ctrl)
		peer1Mock.EXPECT().SendRaw(PrevoteNetworkMsg, payload)

		peers := make(map[common.Address]consensus.Peer)
		peers[peerAddr1] = peer1Mock

		broadcaster := consensus.NewMockBroadcaster(ctrl)
		broadcaster.EXPECT().FindPeer(peerAddr1).Return(peer1Mock, true)

		tendermintC := interfaces.NewMockCore(ctrl)
		tendermintC.EXPECT().CurrentHeightMessages().Return(messages)

		gossiper := interfaces.NewMockGossiper(ctrl)
		gossiper.EXPECT().SetBroadcaster(broadcaster).Times(1)
		b := &Backend{
			logger:   log.New("backend", "test", "id", 0),
			gossiper: gossiper,
			core:     tendermintC,
		}
		b.SetBroadcaster(broadcaster)

		b.SyncPeer(peerAddr1)

		wait := time.NewTimer(time.Second)
		<-wait.C
	})
}

func TestBackendLastCommittedProposal(t *testing.T) {
	t.Run("return current block", func(t *testing.T) {
		block := types.NewBlockWithHeader(&types.Header{})

		b := &Backend{
			currentBlock: func() *types.Block {
				return block
			},
			logger: log.New("backend", "test", "id", 0),
		}

		bl := b.HeadBlock()
		if !reflect.DeepEqual(bl, block) {
			t.Fatalf("expected %v, got %v", block, bl)
		}
	})
}

// Test get contract ABI, it should have the default abi before contract upgrade.
func TestBackendGetContractABI(t *testing.T) {
	chain, engine := newBlockChain(1)
	block, err := makeBlock(chain, engine, chain.Genesis())
	if err != nil {
		t.Fatal(err)
	}
	_, err = chain.InsertChain(types.Blocks{block})
	if err != nil {
		t.Fatal(err)
	}
	contractABI := engine.GetContractABI()
	// the chain has the ABI of the release when the genesis has none (the default contract)
	if contractABI == nil || len(contractABI.Methods) == 0 {
		t.Fatalf("unexpected returned ABI")
	}
	expectedABI, err := abi.JSON(strings.NewReader(chain.Config().AutonityContractConfig.ABI))
	if err != nil {
		t.Fatal(err)
	}
	if len(contractABI.Methods) != len(expectedABI.Methods) {
		t.Fatalf("unexpected returned ABI: %d methods, want %d", len(contractABI.Methods), len(expectedABI.Methods))
	}
}

// in this test, we can set n to 1, and it means we can process Istanbul and commit a
// block by one node. Otherwise, if n is larger than 1, we have to generate
// other fake events to process Istanbul.
func newBlockChain(n int) (*core.BlockChain, *Backend) {
	genesis, nodeKeys, consensusKeys := getGenesisAndKeys(n)

	memDB := rawdb.NewMemoryDatabase()
	cfg := config.DefaultConfig()
	// Use the first key as private key
	b := New(cfg, nodeKeys[0], consensusKeys[0], memDB, genesis.Config, &vm.Config{}, nil, nil, nil, log.Root(), false)

	genesis.MustCommit(memDB)
	blockchain, err := core.NewBlockChain(memDB, nil, genesis.Config, b, vm.Config{}, nil, nil, nil, nil)
	if err != nil {
		panic(err)
	}
	b.SetBlockchain(blockchain)

	err = b.Start(context.Background(), blockchain, blockchain.CurrentBlock, blockchain.HasBadBlock)
	if err != nil {
		panic(err)
	}

	return blockchain, b
}

func getGenesisAndKeys(n int) (*core.Genesis, []*ecdsa.PrivateKey, []blst.SecretKey) {
	genesis := core.DefaultGenesisBlock()
	// These tests need the validators, not the thousands of accounts of the default genesis. The snapshot
	// generator of go-ethereum 1.10.3 clears the old storage of every account, and the iterator of the
	// memory database walks the whole database for each: 4 seconds for each chain the tests create.
	genesis.Alloc = core.GenesisAlloc{}
	// Setup committee
	var nodeKeys = make([]*ecdsa.PrivateKey, n)
	var addrs = make([]common.Address, n)
	var consensusKeys = make([]blst.SecretKey, n)
	for i := 0; i < n; i++ {
		nodeKeys[i], _ = crypto.GenerateKey()
		addrs[i] = crypto.PubkeyToAddress(nodeKeys[i].PublicKey)
		genesis.Alloc[addrs[i]] = core.GenesisAccount{Balance: new(big.Int).SetUint64(uint64(math.Pow10(18)))}
		consensusKey, err := blst.RandKey()
		if err != nil {
			panic(err)
		}
		consensusKeys[i] = consensusKey
	}

	// generate genesis block

	genesis.Config = params.TestChainConfig
	genesis.Config.Ethash = nil
	genesis.GasLimit = 10000000
	genesis.Config.AutonityContractConfig = &params.AutonityContractGenesis{
		MinBaseFee:       0,
		EpochPeriod:      5,
		UnbondingPeriod:  5,
		BlockPeriod:      1,
		MaxCommitteeSize: 100,
	}
	// force enable Tendermint engine
	genesis.Config.Tendermint = &params.TendermintConfig{}
	genesis.Difficulty = defaultDifficulty
	genesis.Nonce = emptyNonce.Uint64()
	genesis.Mixhash = types.TendermintDigest
	genesis.Timestamp = 1

	AppendValidators(genesis, nodeKeys, consensusKeys)
	err := genesis.Config.AutonityContractConfig.Prepare(params.AutonityVersionTendermint)
	if err != nil {
		panic(err)
	}

	return genesis, nodeKeys, consensusKeys
}

func AppendValidators(genesis *core.Genesis, keys []*ecdsa.PrivateKey, consensusKeys []blst.SecretKey) {
	if genesis.Config == nil {
		genesis.Config = &params.ChainConfig{}
	}
	if genesis.Config.AutonityContractConfig == nil {
		genesis.Config.AutonityContractConfig = &params.AutonityContractGenesis{}
	}

	if genesis.Config.OracleContractConfig == nil {
		genesis.Config.OracleContractConfig = &params.OracleContractGenesis{}
	}

	for i := range keys {
		nodeAddr := crypto.PubkeyToAddress(keys[i].PublicKey)
		node := enode.NewV4(&keys[i].PublicKey, nil, 0, 0)
		oracleKey, err := crypto.GenerateKey()
		if err != nil {
			panic(err)
		}

		genesis.Config.AutonityContractConfig.Validators = append(
			genesis.Config.AutonityContractConfig.Validators,
			&params.Validator{
				NodeAddress:   &nodeAddr,
				OracleAddress: crypto.PubkeyToAddress(oracleKey.PublicKey),
				Treasury:      nodeAddr,
				Enode:         node.URLv4(),
				BondedStake:   new(big.Int).SetUint64(100),
				ConsensusKey:  consensusKeys[i].PublicKey().Marshal(),
			})
		genesis.Committee = append(genesis.Committee, types.CommitteeMember{
			Address:           nodeAddr,
			VotingPower:       new(big.Int).SetUint64(1),
			ConsensusKeyBytes: consensusKeys[i].PublicKey().Marshal(),
		})
	}
}

func makeHeader(parent *types.Block) *types.Header {
	header := &types.Header{
		ParentHash: parent.Hash(),
		Number:     parent.Number().Add(parent.Number(), common.Big1),
		GasLimit:   core.CalcGasLimit(parent.GasUsed(), parent.GasLimit(), 8000000, 8000000),
		GasUsed:    0,
		Extra:      parent.Extra(),
		Time:       new(big.Int).Add(big.NewInt(int64(parent.Time())), new(big.Int).SetUint64(1)).Uint64(),
		Difficulty: defaultDifficulty,
		MixDigest:  types.TendermintDigest,
		Round:      0,
	}
	return header
}

func makeBlock(chain *core.BlockChain, engine *Backend, parent *types.Block) (*types.Block, error) {
	block, err := makeBlockWithoutSeal(chain, engine, parent)
	if err != nil {
		return nil, err
	}

	block, err = engine.Seal(chain, block, nil)
	if err != nil {
		return nil, err
	}

	return block, nil
}

func makeBlockWithoutSeal(chain *core.BlockChain, engine *Backend, parent *types.Block) (*types.Block, error) {
	header := makeHeader(parent)
	_ = engine.Prepare(chain, header)

	state, _, _ := chain.StateAt(parent.Root())
	block, err := engine.Finalize(chain, header, state, nil, nil, nil)
	if err != nil {
		return nil, err
	}

	// Write state changes to db
	root, err := state.Commit(chain.Config().IsEIP158(block.Header().Number))
	if err != nil {
		return nil, fmt.Errorf("state write error: %v", err)
	}
	if err := state.Database().TrieDB().Commit(root, false, nil); err != nil {
		return nil, fmt.Errorf("trie write error: %v", err)
	}

	return block, nil
}
