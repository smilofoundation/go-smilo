package backend

import (
	"bytes"
	"errors"
	"path/filepath"
	"slices"

	"github.com/ethereum/go-ethereum/common"

	qbftCore "go-smilo/src/blockchain/smilobft/consensus/qbft/core"
	"go-smilo/src/blockchain/smilobft/consensus/safetyfile"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// rejoinFile, next to the safety file, lets a validator which lost that file (or whose chain went back below it) start
// with an empty one, at the risk of the operator. It works once: the engine removes it.
const rejoinFile = "qbft-rejoin"

// safetyMarker is, with the address of the validator, the key of the chain database which says that this validator has had
// a safety file: a file which is missing after that is lost. A database without it is a new one, one of a release which did
// not write the file, or one which was copied from the node of another key.
const safetyMarker = "qbft-safety-written-"

func (sb *Backend) markerKey() []byte { return append([]byte(safetyMarker), sb.address.Bytes()...) }

// ErrLostSafety is returned when the safety data of a validator is gone: it could sign two messages in one round.
var ErrLostSafety = errors.New("qbft: the safety data of this validator (what it signed, the block it prepared) is missing. " +
	"If the operator accepts the risk of signing twice (an old copy of \"qbft-safety\" has the same risk), create the empty file \"qbft-rejoin\" next to it and start again")

// SaveState implements qbftCore.Backend.SaveState: the safety data is on disk when it returns.
func (sb *Backend) SaveState(data []byte) error {
	sb.stateMu.Lock()
	defer sb.stateMu.Unlock()
	sb.state = bytes.Clone(data)
	if sb.statePath == "" {
		return nil
	}
	return safetyfile.Write(sb.statePath, safetyfile.Wrap(sb.owner(), data))
}

// LoadState implements qbftCore.Backend.LoadState: what was saved last, nil when nothing was.
func (sb *Backend) LoadState() ([]byte, error) {
	sb.stateMu.Lock()
	defer sb.stateMu.Unlock()
	if sb.state != nil {
		return bytes.Clone(sb.state), nil
	}
	if sb.statePath == "" {
		return nil, nil
	}
	data, _, err := sb.readState()
	return data, err
}

// owner is whose safety data the file of this node holds: the chain of the database and the key of the validator.
func (sb *Backend) owner() safetyfile.Owner {
	owner := safetyfile.Owner{Validator: sb.address}
	if sb.db != nil {
		owner.Genesis = rawdb.ReadCanonicalHash(sb.db, 0)
	}
	return owner
}

// readState is the data of the safety file, and false when there is none of this validator: no file, or the file of
// another chain or another key (the data directory was used for them).
func (sb *Backend) readState() ([]byte, bool, error) {
	content, err := safetyfile.Read(sb.statePath)
	if err != nil || content == nil {
		return nil, false, err
	}
	data, ours := safetyfile.Unwrap(sb.owner(), content)
	return data, ours, nil
}

// checkSafety runs before the engine starts. A validator whose database says that it had a safety file, and which has
// none of its own, has lost it. Any other node without one gets an empty one now. A data directory which was removed as a
// whole can not be told from a new one.
func (sb *Backend) checkSafety() error {
	data, present, err := sb.readState()
	if err != nil {
		return err
	}
	head, validators, err := sb.head()
	if err != nil {
		return err
	}
	rejoin := filepath.Join(filepath.Dir(sb.statePath), rejoinFile)
	if ok, err := safetyfile.Exists(rejoin); err != nil {
		return err
	} else if ok {
		// a file which is there and not ahead of the chain is what the validator needs: it is not thrown away
		if height, good := qbftCore.RecordHeight(data); present && good && height <= head+1 {
			sb.logger.Warn("QBFT: the file qbft-rejoin has no effect, the safety data is there")
		} else {
			sb.logger.Warn("QBFT: the file qbft-rejoin is there: this validator starts with empty safety data, and can sign again what it signed before")
			if err := sb.writeFirstState(); err != nil {
				return err
			}
		}
		return safetyfile.Remove(rejoin)
	}
	if present {
		return sb.mark() // what is in it is for the core to judge
	}
	if head > 0 {
		marked, err := sb.marked()
		if err != nil {
			return err
		}
		// a file of another key or chain is not a lost one: it refuses a validator of the head only. No file at all
		// refuses also a node which is not one, on a chain whose validators vote: a validator which a vote adds or has
		// dropped can be a validator at the height it is going to sign in.
		there, err := safetyfile.Exists(sb.statePath)
		if err != nil {
			return err
		}
		if marked && ((!there && sb.voting.Configured()) || slices.Contains(validators, sb.address)) {
			return ErrLostSafety
		}
	}
	return sb.writeFirstState()
}

// writeFirstState writes the empty record, and then the marker: a crash between the two leaves a file and no marker.
func (sb *Backend) writeFirstState() error {
	if err := sb.SaveState(qbftCore.EmptyRecord()); err != nil {
		return err
	}
	return sb.mark()
}

func (sb *Backend) mark() error {
	if sb.db == nil {
		return nil
	}
	return sb.db.Put(sb.markerKey(), []byte{1})
}

// marked is true when this node has had a safety file.
func (sb *Backend) marked() (bool, error) {
	if sb.db == nil {
		return false, nil
	}
	return sb.db.Has(sb.markerKey())
}

// head is the number of the head of the database and the validators its header names: zero for a database without a chain.
func (sb *Backend) head() (uint64, []common.Address, error) {
	if sb.db == nil {
		return 0, nil, nil
	}
	hash := rawdb.ReadHeadBlockHash(sb.db)
	if hash == (common.Hash{}) {
		return 0, nil, nil
	}
	number, ok := rawdb.ReadHeaderNumber(sb.db, hash)
	if ok && number == 0 {
		return 0, nil, nil
	}
	var header *types.Header
	if ok {
		header = rawdb.ReadHeader(sb.db, hash, number)
	}
	if header == nil {
		return 0, nil, errors.New("qbft: the header of the head of the chain can not be read")
	}
	validators, err := validatorsOf(header)
	return number, validators, err
}
