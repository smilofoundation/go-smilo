// Copyright 2019 The go-smilo Authors
// Copyright 2016 The go-ethereum Authors
// This file is part of the go-ethereum library.
//
// The go-ethereum library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-ethereum library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-ethereum library. If not, see <http://www.gnu.org/licenses/>.

package privatetransactionmanager

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ethereum/go-ethereum/log"
	"github.com/patrickmn/go-cache"
)

type BlackboxVault struct {
	path               string // what the vault is configured with: its socket or its config file
	cache              *cache.Cache
	isBlackboxNotInUse bool

	mu   sync.Mutex
	node *Client // nil until the vault could be set up

	rawVault atomic.Bool // the vault is a release which keeps the key of a raw transaction (MinRawVaultVersion)
}

var (
	ErrBlackboxIsNotStarted = errors.New("private transaction manager is not started")
)

// UnreachableError says that the vault of this node could not be asked for a
// payload. It is NOT the answer "this node is no party": a node which executes
// the transaction without that answer can end with a wrong private state, so
// whoever gets this error has to wait for the vault or give up the execution.
type UnreachableError struct {
	Hash []byte // the hash of the payload which was asked for
	Err  error
}

func (e *UnreachableError) Error() string {
	return fmt.Sprintf("the private transaction manager cannot be reached: %v", e.Err)
}

func (e *UnreachableError) Unwrap() error { return e.Err }

// client is the connection to the vault. A vault which could not be set up (it
// was not running when the node started) is tried again at every call.
func (b *BlackboxVault) client() (*Client, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.node != nil {
		return b.node, nil
	}
	node, err := connect(b.path)
	if err != nil {
		return nil, err
	}
	b.node = node
	return node, nil
}

func (b *BlackboxVault) Post(data []byte, from string, to []string) (out []byte, err error) {
	if b == nil || b.isBlackboxNotInUse {
		log.Error("Could not start Blackbox, Post, PostData, ", "b", b, "error", ErrBlackboxIsNotStarted)
		return nil, ErrBlackboxIsNotStarted
	}
	if len(data) > MaxPayloadSize {
		return nil, ErrPayloadTooLarge
	}
	node, err := b.client()
	if err != nil {
		return nil, err
	}
	out, err = node.PostData(data, from, to)
	if err != nil {
		log.Error("Could Post to Blackbox, Post, PostData, ", "error", err)
		return nil, err
	}
	b.cache.Set(string(out), data, cache.DefaultExpiration)
	return out, nil
}

func (b *BlackboxVault) StoreRaw(data []byte, from string) (out []byte, err error) {
	if b == nil || b.isBlackboxNotInUse {
		log.Error("Could not start Blackbox, Post, PostData, ", "b", b, "error", ErrBlackboxIsNotStarted)
		return nil, ErrBlackboxIsNotStarted
	}
	if len(data) > MaxPayloadSize {
		return nil, ErrPayloadTooLarge
	}
	node, err := b.client()
	if err != nil {
		return nil, err
	}
	out, err = node.StorePayload(data, from)
	if err != nil {
		return nil, err
	}
	b.cache.Set(string(out), data, cache.DefaultExpiration)
	return out, nil
}

func (b *BlackboxVault) PostRawTransaction(data []byte, to []string) (out []byte, err error) {
	if b == nil || b.isBlackboxNotInUse {
		log.Error("Could not start Blackbox, Post, PostData, ", "b", b, "error", ErrBlackboxIsNotStarted)
		return nil, ErrBlackboxIsNotStarted
	}
	if len(data) > MaxPayloadSize {
		return nil, ErrPayloadTooLarge
	}
	node, err := b.client()
	if err != nil {
		return nil, err
	}
	if !b.rawVault.Load() {
		// an older vault would make the payload again under another key and send it, and no party could read it
		version, err := node.Version()
		if err != nil {
			return nil, err
		}
		if !versionAtLeast(version, MinRawVaultVersion) {
			return nil, fmt.Errorf("the vault is release %q: a raw private transaction needs Smilo-blackbox %s or later", version, MinRawVaultVersion)
		}
		b.rawVault.Store(true)
	}
	out, err = node.PostDataRawTransaction(data, to)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// slowAnswer is how long an answer of "no payload" takes for it to be
// remembered. The vault answers for a hash it does not know in under a
// millisecond.
var slowAnswer = 10 * time.Millisecond

// Get gives the payload of a hash. No payload and no error: the vault was
// asked and has none for this node. An *UnreachableError: the vault could not
// be asked.
//
// Who sends a transaction chooses its hash, and can put a payload into the
// vault of another party which that vault cannot read: so nothing which belongs
// to one hash only may count as unreachable, or a sender could stop a node.
func (b *BlackboxVault) Get(data []byte) ([]byte, error) {
	if b == nil || b.isBlackboxNotInUse {
		log.Error("Could not start Blackbox, Get ", "error", ErrBlackboxIsNotStarted)
		return nil, ErrBlackboxIsNotStarted
	}
	if len(data) == 0 {
		return data, nil
	}
	dataStr := string(data)
	if x, found := b.cache.Get(dataStr); found {
		return x.([]byte), nil
	}
	node, err := b.client()
	if err != nil {
		return nil, &UnreachableError{Hash: data, Err: err}
	}
	for attempt := 1; ; attempt++ {
		start := time.Now()
		payload, err := node.GetData(data)
		var answered *answeredError
		switch {
		case err == nil:
			b.cache.Set(dataStr, payload, cache.DefaultExpiration)
			return payload, nil
		case errors.As(err, &answered):
			// Not cached, the payload may come later, but for a slow answer: a
			// sender can put a payload into the vault which it takes long to
			// refuse, and name it in many transactions. The same for one which is
			// too large to be read.
			if err == errPayloadTooLarge || time.Since(start) >= slowAnswer {
				b.cache.Set(dataStr, []byte(nil), cache.DefaultExpiration)
			}
			log.Debug("The vault has no payload for this node", "hash", fmt.Sprintf("%x", data), "answer", err)
			return nil, nil
		}
		// No whole answer. Another question, for a hash which nobody has, tells
		// whether this is the vault or this one payload.
		if alive := ping(node); alive != nil {
			return nil, &UnreachableError{Hash: data, Err: alive}
		}
		if attempt == 2 {
			log.Error("The vault answers, but not for this payload: taken as not a party", "hash", fmt.Sprintf("%x", data), "err", err)
			b.cache.Set(dataStr, []byte(nil), cache.DefaultExpiration)
			return nil, nil
		}
	}
}

// ping asks the vault for a payload which nobody has. It reads its database for
// this, which /upcheck does not.
func ping(node *Client) error {
	key := make([]byte, 64)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	_, err := node.GetData(key)
	var answered *answeredError
	if err == nil || errors.As(err, &answered) {
		return nil
	}
	return err
}

// connect sets up the client of a running vault.
func connect(path string) (*Client, error) {
	info, err := os.Lstat(path)
	if err != nil {
		log.Error("Could not start Blackbox, New, os.Lstat ", "path", path, "error", err)
		return nil, err
	}
	// We accept either the socket or a configuration file that points to
	// a socket.
	isSocket := info.Mode()&os.ModeSocket != 0
	if !isSocket {
		cfg, err := LoadConfig(path)
		if err != nil {
			log.Error("Could not start Blackbox, New, LoadConfig, ", "path", path, "error", err)
			return nil, err
		}
		path = filepath.Join(cfg.WorkDir, cfg.Socket)
	}
	err = RunNode(path)
	if err != nil {
		log.Error("Could not start Blackbox, New, RunNode, ", "path", path, "error", err)
		return nil, err
	}
	n, err := CreateClient(path)
	if err != nil {
		log.Error("Could not start Blackbox, New, CreateClient, ", "path", path, "error", err)
		return nil, err
	}
	return n, nil
}

// New sets up the vault at path, which has to be running.
func New(path string) (*BlackboxVault, error) {
	node, err := connect(path)
	if err != nil {
		return nil, err
	}
	b := newVault(path)
	b.node = node
	return b, nil
}

func newVault(path string) *BlackboxVault {
	return &BlackboxVault{path: path, cache: cache.New(5*time.Minute, 5*time.Minute)}
}

// CreateNew gives the vault of a node: of a vault which is not running too, it
// is connected when it is first needed. "ignore" is a node without a vault.
func CreateNew(path string) *BlackboxVault {
	log.Debug("############################## Connecting to BlackBox, CreateNew, ", "path", path)
	if strings.EqualFold(path, "ignore") {
		return &BlackboxVault{isBlackboxNotInUse: true}
	}
	b := newVault(path)
	if _, err := b.client(); err != nil {
		log.Error("The private transaction manager cannot be reached: blocks with private transactions wait for it", "path", path, "error", err)
	}
	return b
}
