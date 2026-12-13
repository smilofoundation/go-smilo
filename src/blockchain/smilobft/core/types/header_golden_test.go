package types

import (
	"bytes"
	"fmt"
	"math/big"
	"sort"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
)

// goldenHeaders are headers of every form a chain of go-smilo has had before the Cancun fork: none of them has
// a field of the Cancun fork, so their encoding and their hash must not change when the header learns them.
func goldenHeaders() map[string]*Header {
	base := func() *Header {
		return &Header{
			ParentHash:  common.HexToHash("0x01"),
			UncleHash:   EmptyUncleHash,
			Coinbase:    common.HexToAddress("0xcc"),
			Root:        common.HexToHash("0x02"),
			TxHash:      EmptyRootHash,
			ReceiptHash: EmptyRootHash,
			Difficulty:  big.NewInt(131072),
			Number:      big.NewInt(7),
			GasLimit:    30000000,
			GasUsed:     21000,
			Time:        1000,
			Extra:       []byte("golden"),
			MixDigest:   common.HexToHash("0x03"),
			Nonce:       EncodeNonce(9),
		}
	}
	headers := map[string]*Header{}

	legacy := base()
	headers["legacy"] = legacy

	london := base()
	london.BaseFee = big.NewInt(875000000)
	headers["london"] = london

	shanghai := base()
	shanghai.BaseFee = big.NewInt(875000000)
	withdrawals := common.HexToHash("0x04")
	shanghai.WithdrawalsHash = &withdrawals
	headers["shanghai"] = shanghai

	tendermint := tendermintTestHeader()
	headers["tendermint"] = tendermint

	tendermintLondon := tendermintTestHeader()
	tendermintLondon.BaseFee = big.NewInt(1000)
	tendermintLondon.WithdrawalsHash = &withdrawals
	headers["tendermint-shanghai"] = tendermintLondon

	sport := base()
	sport.MixDigest = SportDigest
	sportExtra, err := rlp.EncodeToBytes(&SportExtra{
		Fullnodes:     []common.Address{common.HexToAddress("0xaa"), common.HexToAddress("0xbb")},
		Seal:          bytes.Repeat([]byte{1}, 65),
		CommittedSeal: [][]byte{bytes.Repeat([]byte{2}, 65)},
	})
	if err != nil {
		panic(err)
	}
	sport.Extra = append(bytes.Repeat([]byte{0}, SportExtraVanity), sportExtra...)
	headers["sport"] = sport

	bft := base()
	bft.MixDigest = BFTDigest
	bftExtra, err := rlp.EncodeToBytes(&BFTExtra{
		Validators:    []common.Address{common.HexToAddress("0xaa"), common.HexToAddress("0xbb")},
		Seal:          bytes.Repeat([]byte{1}, 65),
		CommittedSeal: [][]byte{bytes.Repeat([]byte{2}, 65)},
	})
	if err != nil {
		panic(err)
	}
	bft.Extra = append(bytes.Repeat([]byte{0}, BFTExtraVanity), bftExtra...)
	headers["istanbul"] = bft
	return headers
}

// goldenHeaderFingerprint is what has to stay the same for a header without the fields of the Cancun fork: the
// hash of its RLP encoding, its hash and, for the headers of the BFT engines, the hash they sign.
func goldenHeaderFingerprint(name string, header *Header) string {
	encoded, err := rlp.EncodeToBytes(header)
	if err != nil {
		panic(err)
	}
	signed := ""
	if header.MixDigest == TendermintDigest || header.MixDigest == BFTDigest {
		signed = " sig=" + SigHash(header).Hex()
	}
	return fmt.Sprintf("%s rlp=%s hash=%s%s", name, crypto.Keccak256Hash(encoded).Hex(), header.Hash().Hex(), signed)
}

// The values were computed with the header before it had the fields of the Cancun fork (v1.13.0.0).
var goldenHeaderFingerprints = map[string]string{
	"istanbul":            "istanbul rlp=0x4268d133ee082b6aa6245d65d0820af63864595e8abb30787f68be89ffc3e050 hash=0xd8da8016653107fc52f6fd11b990cd4c50456140c92efb43a0eab7ff5659224e sig=0xc8732d68ddc569ac49a0547c81c59a1410789331a5f7075407ac3ba1adcdd091",
	"legacy":              "legacy rlp=0x9405c2d41f1494934097e061aead49680796d917fc5d3f393c07a56bdd1a0cf7 hash=0x9405c2d41f1494934097e061aead49680796d917fc5d3f393c07a56bdd1a0cf7",
	"london":              "london rlp=0xc604187f643b0e496ee53ab3afce6fdfb6eb705c4d1c6439710d0d4cccd4348d hash=0xc604187f643b0e496ee53ab3afce6fdfb6eb705c4d1c6439710d0d4cccd4348d",
	"shanghai":            "shanghai rlp=0xeeb05aa20e2e768223ab02931f26bb8beacc2dad8e78a57c6f78b6dde7751cdf hash=0xeeb05aa20e2e768223ab02931f26bb8beacc2dad8e78a57c6f78b6dde7751cdf",
	"sport":               "sport rlp=0x47f61fe2f699b1b2ec073611d26f35d207a23fd6c92c4a6dceaaa86c955d1dd3 hash=0x5825011f9d06251b7d8b6caba8b38e0e19f976b54a4f1e395ae238c2b91f3a05",
	"tendermint":          "tendermint rlp=0x91a37990fe250e04ffc44f0d74c5c1cf48663ba7f2eca57fc37f63db2b420c3d hash=0x6bb8959f5b3fc8804ceb7309fcf36bbfdef136c7edd690bc3f22060ebb1cb70d sig=0xbba74c8694bb5b989acac117a36b0f9dd45825164bb9858115681c50a536da90",
	"tendermint-shanghai": "tendermint-shanghai rlp=0x5084cdda2242548538e2216cdfd241eefc6493f9e73b0f288589fd79efa03c1d hash=0x75bcf839a610f155289f37a2600a9099f2f7d9efb6fc11880110c71ab5d6c6dd sig=0x7218787a72c2353bcc55f294388e7ab36d8de1e06a1e6da01a975e23f8a47a29",
}

func TestHeaderWithoutCancunFieldsKeepsEncodingAndHash(t *testing.T) {
	headers := goldenHeaders()
	var names []string
	for name := range headers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		have := goldenHeaderFingerprint(name, headers[name])
		if want := goldenHeaderFingerprints[name]; have != want {
			t.Errorf("header %s changed:\nhave %s\nwant %s", name, have, want)
		}
	}
}
