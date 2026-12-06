package tendermint

import (
	lru "github.com/hashicorp/golang-lru"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/crypto/autcrypto"
)

var (
	signatureCacheSize = 5000 // Number of recent addresses from ecrecover
	signatureCache, _  = lru.NewARC(signatureCacheSize)
)

func SigToAddr(hash common.Hash, sig []byte) (common.Address, error) {
	var cacheKey [autcrypto.SealLength + common.HashLength]byte
	copy(cacheKey[:], hash[:])
	copy(cacheKey[common.HashLength:], sig)

	if data, ok := signatureCache.Get(cacheKey); ok {
		return data.(common.Address), nil
	}
	addr, err := autcrypto.SigToAddr(hash[:], sig)
	if err != nil {
		return common.Address{}, err
	}
	signatureCache.Add(cacheKey, addr)
	return addr, nil
}
