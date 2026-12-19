package safetyfile

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
)

// Owner is whose safety data a file holds: the chain, by the hash of its genesis, and the key of the validator. The file
// stays in the data directory when the chain data is removed and when the key of the node changes, so it must say what it
// is about.
type Owner struct {
	Genesis   common.Hash
	Validator common.Address
}

// version marks a file with an owner: the files of the releases before are the bare record of the engine, which starts
// with a list or a number above this.
const version = 0x53616665

type envelope struct {
	Version   uint64
	Genesis   common.Hash
	Validator common.Address
	Data      []byte
}

// Wrap is the content of the file for the data of the owner.
func Wrap(o Owner, data []byte) []byte {
	content, err := rlp.EncodeToBytes(&envelope{Version: version, Genesis: o.Genesis, Validator: o.Validator, Data: data})
	if err != nil {
		panic(err) // plain values
	}
	return content
}

// Unwrap is the data in the content of a file, and ours is false when it is the data of another chain or another key. A
// content without an owner (an older release, or what is not a record at all) is taken as it is, and as ours: the engine
// judges it. A genesis which is not known (zero) is not compared.
func Unwrap(o Owner, content []byte) (data []byte, ours bool) {
	var e envelope
	if err := rlp.DecodeBytes(content, &e); err != nil || e.Version != version {
		return content, true
	}
	if e.Validator != o.Validator || (e.Genesis != o.Genesis && e.Genesis != (common.Hash{}) && o.Genesis != (common.Hash{})) {
		return nil, false
	}
	return e.Data, true
}
