package stageb

import "github.com/ethereum/go-ethereum/common"

// StateDB is the part of the state database the tree uses (the same two methods the staking package uses).
type StateDB interface {
	GetState(addr common.Address, key common.Hash) common.Hash
	SetState(addr common.Address, key, value common.Hash)
}

type stateStorage struct {
	db   StateDB
	addr common.Address
}

// NewStateStorage is the storage of the tree in the state of an account (the reserved account of the stakers).
func NewStateStorage(db StateDB, addr common.Address) Storage { return stateStorage{db, addr} }

func (s stateStorage) Get(k common.Hash) common.Hash { return s.db.GetState(s.addr, k) }
func (s stateStorage) Set(k, v common.Hash)          { s.db.SetState(s.addr, k, v) }
