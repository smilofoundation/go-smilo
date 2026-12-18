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
)

// rejoinFile, next to the safety file, lets a validator which lost that file (or whose chain went back below it) start
// with an empty one, at the risk of the operator. It works once: the engine removes it.
const rejoinFile = "qbft-rejoin"

// safetyMarker is the key of the chain database which says that this node has had a safety file: a file which is missing
// after that is lost. A database without it is a new one, or one of a release which did not write the file.
var safetyMarker = []byte("qbft-safety-written")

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
	return safetyfile.Write(sb.statePath, data)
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
	return safetyfile.Read(sb.statePath)
}

// checkSafety runs before the engine starts. A validator whose database says that it had a safety file, and which has
// none, has lost it. Any other node without the file gets an empty one now. A data directory which was removed as a whole
// can not be told from a new one.
func (sb *Backend) checkSafety() error {
	rejoin := filepath.Join(filepath.Dir(sb.statePath), rejoinFile)
	if ok, err := safetyfile.Exists(rejoin); err != nil {
		return err
	} else if ok {
		sb.logger.Warn("QBFT: the file qbft-rejoin is there: this validator starts with empty safety data, and can sign again what it signed before")
		if err := sb.writeFirstState(); err != nil {
			return err
		}
		return safetyfile.Remove(rejoin)
	}
	ok, err := safetyfile.Exists(sb.statePath)
	if err != nil {
		return err
	}
	if ok {
		return sb.mark() // what is in it is for the core to judge
	}
	lost, err := sb.lostSafety()
	if err != nil {
		return err
	}
	if lost {
		return ErrLostSafety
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
	return sb.db.Put(safetyMarker, []byte{1})
}

// lostSafety is true when the database has the marker and a chain whose head names this node as a validator.
func (sb *Backend) lostSafety() (bool, error) {
	if sb.db == nil {
		return false, nil
	}
	if marked, err := sb.db.Has(safetyMarker); err != nil || !marked {
		return false, err
	}
	hash := rawdb.ReadHeadBlockHash(sb.db)
	if hash == (common.Hash{}) {
		return false, nil
	}
	number, ok := rawdb.ReadHeaderNumber(sb.db, hash)
	if ok && number == 0 {
		return false, nil
	}
	if !ok {
		return false, errors.New("qbft: the header of the head of the chain can not be read")
	}
	header := rawdb.ReadHeader(sb.db, hash, number)
	if header == nil {
		return false, errors.New("qbft: the header of the head of the chain can not be read")
	}
	validators, err := validatorsOf(header)
	if err != nil {
		return false, err
	}
	return slices.Contains(validators, sb.address), nil
}
