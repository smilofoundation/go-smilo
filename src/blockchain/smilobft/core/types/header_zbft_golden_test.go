package types

import (
	"fmt"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
)

// ZBFT (digest "Smilo ZBFT") has the form of the Tendermint header under its own digest. Its encoding and its hash are pinned here,
// before the stages of the engine add fields (the proof of the VRF of the proposer, the reveals of the beacon, the committee id): a
// field which is encoded for another digest, or an optional one added behind the existing, must not change these.
func zbftGoldenHeaders() map[string]*Header {
	withdrawals := common.HexToHash("0x04")
	plain := tendermintTestHeader()
	plain.MixDigest = ZBFTDigest
	shanghai := tendermintTestHeader()
	shanghai.MixDigest = ZBFTDigest
	shanghai.BaseFee = big.NewInt(1000)
	shanghai.WithdrawalsHash = &withdrawals
	return map[string]*Header{"zbft": plain, "zbft-shanghai": shanghai}
}

func zbftFingerprint(name string, header *Header) string {
	encoded, err := rlp.EncodeToBytes(header)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%s rlp=%s hash=%s sig=%s", name, crypto.Keccak256Hash(encoded).Hex(), header.Hash().Hex(), SigHash(header).Hex())
}

var zbftGoldenFingerprints = map[string]string{
	"zbft":          "zbft rlp=0x61d1ccc87b9819e42f36502806b5c238f20bcb8d5815e5c2b9f917ce0fc203d5 hash=0x0a3c2f2c84fe161f0d54e296822fb3061fbadbb35b225a0acd65d74e17e7e3d1 sig=0xc7df9113feb8ad2efeea9f1c6a9fc076799c35d3af6b6f34221703891aef8313",
	"zbft-shanghai": "zbft-shanghai rlp=0x81329daa8961851a0becfcac78d7c9b295c05241eb533a57bf1611839711d561 hash=0xdcb352430e43efa8bea339b12ffa9947e1a48f4abb9734c6d6dc1c748315454f sig=0x85e8473ab972b62b729ab8c88abb602ae8856aff92d8eec5a89aac7170fb90c8",
}

func TestZBFTHeaderKeepsEncodingAndHash(t *testing.T) {
	for name, header := range zbftGoldenHeaders() {
		if have, want := zbftFingerprint(name, header), zbftGoldenFingerprints[name]; have != want {
			t.Errorf("header %s changed:\nhave %s\nwant %s", name, have, want)
		}
	}
}
