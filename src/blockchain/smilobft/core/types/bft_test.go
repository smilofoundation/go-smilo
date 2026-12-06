package types

import (
	"go-smilo/src/blockchain/smilobft/cmn"
	"math/big"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
	"go-smilo/src/blockchain/smilobft/params"

	"github.com/ethereum/go-ethereum/common"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// The constants of the Tendermint headers are those of Autonity v1.1.1 computed with go-smilo's digest of Tendermint
// blocks (TendermintDigest, Autonity uses the digest of Istanbul): with both digests set to the one of Autonity every
// hash equals Autonity's, which was checked when the tests of 1.1.1 were ported. The hash of an empty header is that of
// go-smilo's header encoding (the same as before 1.1.1).
func TestHeaderHash(t *testing.T) {
	originalHeader := Header{
		ParentHash:  common.HexToHash("0000H45H"),
		UncleHash:   common.HexToHash("0000H45H"),
		Coinbase:    common.HexToAddress("0000H45H"),
		Root:        common.HexToHash("0000H00H"),
		TxHash:      common.HexToHash("0000H45H"),
		ReceiptHash: common.HexToHash("0000H45H"),
		Difficulty:  big.NewInt(1337),
		Number:      big.NewInt(1337),
		GasLimit:    1338,
		GasUsed:     1338,
		Time:        1338,
		BaseFee:     big.NewInt(0),
		Extra:       []byte("Extra data Extra data Extra data  Extra data  Extra data  Extra data  Extra data Extra data"),
		MixDigest:   common.HexToHash("0x0000H45H"),
	}
	PosHeader := originalHeader
	PosHeader.MixDigest = TendermintDigest

	originalHeaderHash := common.HexToHash("0xda0ef4df9161184d34a5af7e80b181626f197781e1c51557522047b0eaa63605")
	posHeaderHash := common.HexToHash("0xcaa58c635aff5f427eb44e07e12b391fb92a25a6ff5aec13d42e084a8cf318c0")

	quorumCertificate := &AggregateSignature{}
	testKey, err := blst.SecretKeyFromHex("667e85b8b64622c4b8deadf59964e4c6ae38768a54dbbbc8bbd926777b896584")
	require.NoError(t, err)
	quorumCertificate.Signature = testKey.Sign([]byte("0xcafe")).(*blst.BlsSignature)
	quorumCertificate.Signers = NewSigners(1)
	quorumCertificate.Signers.increment(0, common.Big1)

	activityProof := quorumCertificate.Copy()

	// add committee to header's EpochExtra.
	c := &Committee{
		Members: []CommitteeMember{
			{
				Address:           common.HexToAddress("0x1234566"),
				VotingPower:       new(big.Int).SetUint64(12),
				ConsensusKeyBytes: testKey.PublicKey().Marshal(),
				ConsensusKey:      testKey.PublicKey(),
			},
			{
				Address:           common.HexToAddress("0x13371337"),
				VotingPower:       new(big.Int).SetUint64(1337),
				ConsensusKeyBytes: testKey.PublicKey().Marshal(),
				ConsensusKey:      testKey.PublicKey(),
			},
		},
	}

	epoch := &Epoch{
		PreviousEpochBlock: common.Big0,
		NextEpochBlock:     common.Big256,
		Committee:          c,
		OmissionDelta:      cmn.Big5,
		Eip1559: &Eip1559Params{
			MinBaseFee:               new(big.Int).SetUint64(params.TestMinBaseFee),
			BaseFeeChangeDenominator: new(big.Int).SetUint64(8),
			ElasticityMultiplier:     common.Big2,
			GasLimitBoundDivisor:     new(big.Int).SetUint64(1024),
		},
	}
	signature := testKey.Sign(testKey.PublicKey().Marshal())
	proposerSeal := signature.Marshal()

	epoch2 := epoch.Copy()
	epoch2.OmissionDelta = common.Big2

	testCases := []struct {
		header Header
		hash   common.Hash
	}{
		// Non-BFT header tests, PoS fields should not be taken into account.
		{
			Header{},
			common.HexToHash("0xc3bd2d00745c03048a5616146a96f5ff78e54efb9e5b04af208cdaff6f3830ee"),
		},
		{
			originalHeader,
			originalHeaderHash,
		},
		{
			setExtra(originalHeader, headerExtra{}),
			originalHeaderHash,
		},

		// BFT header tests
		{
			PosHeader, // test 3
			posHeaderHash,
		},
		{
			setExtra(PosHeader, headerExtra{
				QuorumCertificate: quorumCertificate,
			}),
			posHeaderHash,
		},
		{
			setExtra(PosHeader, headerExtra{
				Epoch: epoch,
			}),
			common.HexToHash("0x9bda7f747f5f1a39a537fea140bccef65ed2b431db2d055987e6267ecb013c1c"),
		},
		{
			setExtra(PosHeader, headerExtra{
				Epoch: epoch2,
			}),
			common.HexToHash("0x42b2e85a638f7cd0fda8c9aa6a547936434bbf7e920ac0633ddee01d0001365b"),
		},
		{
			setExtra(PosHeader, headerExtra{
				ProposerSeal: proposerSeal,
			}),
			common.HexToHash("0xb86a1d2ef80c3add719c6610e7b9e01a35523691a499c28e3668221b00ae75b7"),
		},
		{
			setExtra(PosHeader, headerExtra{
				ActivityProof: activityProof,
			}),
			common.HexToHash("0x7fda2cc330bc6de03c4bdf3ac9479b2400215df3eec4df08276fdbbb0daa83f9"),
		},
		{
			setExtra(PosHeader, headerExtra{
				ActivityProofRound: uint64(7),
			}),
			common.HexToHash("0x4e98d31d8c94b9d529d7a24e615aec245afdd395779bd5e190ea7da6a48945fc"),
		},
		{
			setExtra(PosHeader, headerExtra{
				ActivityProof:      activityProof,
				ActivityProofRound: uint64(7),
			}),
			common.HexToHash("0x3bd1197ad37ad594755390d39578f6c906611418eb4572af5540a0b7032066bd"),
		},
		{
			setExtra(PosHeader, headerExtra{
				Round: 1997,
			}),
			posHeaderHash,
		},
		{
			setExtra(PosHeader, headerExtra{
				Round: 3,
			}),
			posHeaderHash,
		},
		{
			setExtra(PosHeader, headerExtra{
				Round: 0,
			}),
			posHeaderHash,
		},
	}
	for i := range testCases {
		if !reflect.DeepEqual(testCases[i].hash, testCases[i].header.Hash()) {
			t.Errorf("test %d, expected: %v, but got: %v", i, testCases[i].hash.Hex(), testCases[i].header.Hash().Hex())
		}
	}
}

func setExtra(h Header, hExtra headerExtra) Header {
	h.ProposerSeal = hExtra.ProposerSeal
	h.Round = hExtra.Round
	h.QuorumCertificate = hExtra.QuorumCertificate
	h.Epoch = hExtra.Epoch
	h.ActivityProof = hExtra.ActivityProof
	h.ActivityProofRound = hExtra.ActivityProofRound
	return h
}
