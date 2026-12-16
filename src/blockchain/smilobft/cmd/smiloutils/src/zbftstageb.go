package src

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/urfave/cli/v2"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb/ledger"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

// The tools of the holder of a seat of a ZBFT stage B chain which need the code of the node: the term keys (a secp256k1 seal key and a BLS
// key), the proofs of possession and the signatures a registration carries. The proofs of the circuits are made by the wallet
// (docs/runbooks/zbft-stageb-wallet.md), which does not import the node: the two meet in JSON files.
//
//	keygen            a new term key: the secrets, the address, the BLS key and the key hash the wallet puts in its notes
//	genesis-note      the genesis entry of a note (its commitment, which the wallet made, and the proof of possession of its key)
//	register-calldata the transaction data of a registration: signs the message of the key over the nullifier, the new commitment and
//	                  the relayer of the prepared registration of the wallet, and puts it together with the proof

// StageBKeyFile is a term key of stage B. It holds both secrets: keep the file private (it is written with mode 0600).
type StageBKeyFile struct {
	Seal    common.Address `json:"seal"`
	SealKey hexutil.Bytes  `json:"sealKey"` // the secp256k1 secret, 32 bytes
	BLS     hexutil.Bytes  `json:"bls"`     // the BLS public key, 48 bytes
	BLSKey  hexutil.Bytes  `json:"blsKey"`  // the BLS secret, 32 bytes
	KeyHash common.Hash    `json:"keyHash"` // h(5, seal, bls): what the wallet puts in a note for this key
}

// NewStageBKey makes a term key from the randomness of the system.
func NewStageBKey() (*StageBKeyFile, error) {
	sk, err := crypto.GenerateKey()
	if err != nil {
		return nil, err
	}
	bk, err := blst.RandKey()
	if err != nil {
		return nil, err
	}
	k := &StageBKeyFile{Seal: crypto.PubkeyToAddress(sk.PublicKey), SealKey: crypto.FromECDSA(sk), BLS: bk.PublicKey().Marshal(), BLSKey: bk.Marshal()}
	kh, err := stageb.KeyHash(k.Seal, k.BLS)
	if err != nil {
		return nil, err
	}
	k.KeyHash = common.Hash(kh.Bytes())
	return k, nil
}

// check reads the secrets back and refuses a file whose parts do not belong together (a hand edited file, a key of another file).
func (k *StageBKeyFile) check() (*blst.SecretKey, error) {
	sk, err := crypto.ToECDSA(k.SealKey)
	if err != nil {
		return nil, fmt.Errorf("the seal key: %w", err)
	}
	if crypto.PubkeyToAddress(sk.PublicKey) != k.Seal {
		return nil, errors.New("the seal key is not the key of the seal address")
	}
	bk, err := blst.SecretKeyFromBytes(k.BLSKey)
	if err != nil {
		return nil, fmt.Errorf("the BLS key: %w", err)
	}
	if string(bk.PublicKey().Marshal()) != string(k.BLS) {
		return nil, errors.New("the BLS secret is not the key of the BLS public key")
	}
	kh, err := stageb.KeyHash(k.Seal, k.BLS)
	if err != nil {
		return nil, err
	}
	if common.Hash(kh.Bytes()) != k.KeyHash {
		return nil, errors.New("the key hash is not the hash of the seal address and the BLS key")
	}
	return &bk, nil
}

// GenesisNote is the genesis entry of a note with the key of the term 0 it holds: the proof of possession is over the message of the
// genesis (the term 0, no nullifier, no relayer, the commitment of the note).
func (k *StageBKeyFile) GenesisNote(chainID *big.Int, commit common.Hash) (*params.ZBFTStageBNote, error) {
	bk, err := k.check()
	if err != nil {
		return nil, err
	}
	if _, err := stageb.ElementFromBytes(commit[:]); err != nil {
		return nil, fmt.Errorf("the commitment is not a field element: %w", err)
	}
	msg := staking.AnonKeyMessage(chainID, 0, k.Seal, k.BLS, common.Hash{}, commit, common.Address{})
	return &params.ZBFTStageBNote{Commit: commit.Bytes(), Key: &params.ZBFTStageBKey{Seal: k.Seal, BLS: k.BLS, POP: (*bk).POPProof(msg).Marshal()}}, nil
}

// PreparedRegister is what the wallet gives for a registration: everything but the two proofs of the key, which only the holder of the key
// can make and which cover the nullifier, the new commitment and the relayer.
type PreparedRegister struct {
	Nullifier common.Hash    `json:"nullifier"`
	NewCommit common.Hash    `json:"newCommit"`
	Term      uint64         `json:"term"`
	NoteRoot  common.Hash    `json:"noteRoot"`
	Relayer   common.Address `json:"relayer"` // the sender of the transaction
	Proof     hexutil.Bytes  `json:"proof"`   // 256 bytes: A, B, C
}

// RegisterCalldata is the data of the registration transaction: the operation byte and the fields of the registration, the key of the
// next term with its proof of possession and its signature (both over the message which names the nullifier, the new commitment and the
// relayer). It decodes the result before it returns it.
func RegisterCalldata(k *StageBKeyFile, chainID *big.Int, prep *PreparedRegister) ([]byte, error) {
	bk, err := k.check()
	if err != nil {
		return nil, err
	}
	if len(prep.Proof) != ledger.ProofSize {
		return nil, fmt.Errorf("the proof has %d bytes, not %d", len(prep.Proof), ledger.ProofSize)
	}
	if kh, err := stageb.KeyHash(k.Seal, k.BLS); err != nil || common.Hash(kh.Bytes()) != k.KeyHash {
		return nil, errors.New("the key hash does not match the key")
	}
	msg := staking.AnonKeyMessage(chainID, prep.Term, k.Seal, k.BLS, prep.Nullifier, prep.NewCommit, prep.Relayer)
	sealKey, err := crypto.ToECDSA(k.SealKey)
	if err != nil {
		return nil, err
	}
	sig, err := crypto.Sign(crypto.Keccak256(msg), sealKey)
	if err != nil {
		return nil, err
	}
	pop := (*bk).POPProof(msg).Marshal()
	data := []byte{vm.StageBOpRegister}
	data = append(data, prep.Nullifier.Bytes()...)
	data = append(data, prep.NewCommit.Bytes()...)
	var term [8]byte
	for i := 0; i < 8; i++ {
		term[7-i] = byte(prep.Term >> (8 * i))
	}
	data = append(data, term[:]...)
	data = append(data, prep.NoteRoot.Bytes()...)
	data = append(data, k.Seal.Bytes()...)
	data = append(data, k.BLS...)
	data = append(data, pop...)
	data = append(data, sig...)
	data = append(data, prep.Proof...)
	args, err := ledger.DecodeRegister(data[1:])
	if err != nil {
		return nil, fmt.Errorf("the calldata does not decode: %w", err)
	}
	if args.Nullifier != prep.Nullifier || args.NewCommit != prep.NewCommit || args.Term != prep.Term || args.NoteRoot != prep.NoteRoot || args.Key.Seal != k.Seal {
		return nil, errors.New("the calldata does not read back as it was made")
	}
	return data, nil
}

func writeJSON(path string, v interface{}, mode os.FileMode) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode) // never over a file: a key file may hold the only copy of a secret
	if err != nil {
		return err
	}
	if _, err := f.Write(append(raw, '\n')); err != nil {
		f.Close()
		os.Remove(path)
		return err
	}
	return f.Close()
}

// parseHash32 reads 32 bytes of hex (with or without 0x): a short or odd string is an error, not a number padded with zeros.
func parseHash32(s string) (common.Hash, error) {
	b, err := hex.DecodeString(strings.TrimPrefix(strings.TrimSpace(s), "0x"))
	if err != nil || len(b) != 32 {
		return common.Hash{}, fmt.Errorf("%q is not 32 bytes of hex", s)
	}
	return common.BytesToHash(b), nil
}

func readJSON(path string, v interface{}) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

var (
	stageBKeyFlag      = &cli.StringFlag{Name: "key", Usage: "the key file (the output of keygen)", Required: true}
	stageBOutFlag      = &cli.StringFlag{Name: "out", Usage: "the file to write", Required: true}
	stageBChainIDFlag  = &cli.Int64Flag{Name: "chain-id", Usage: "the chain id of the genesis", Required: true}
	stageBCommitFlag   = &cli.StringFlag{Name: "commit", Usage: "the commitment of the note (32 bytes, hex)", Required: true}
	stageBPreparedFlag = &cli.StringFlag{Name: "prepared", Usage: "the prepared registration of the wallet (JSON)", Required: true}
)

// StageBCommand is `zbftstageb`: the tools of a holder of a seat of a ZBFT stage B chain.
var StageBCommand = &cli.Command{
	Name:  "zbftstageb",
	Usage: "keys, genesis notes and registration data of a ZBFT stage B chain",
	Subcommands: []*cli.Command{
		{
			Name: "keygen", Usage: "make a term key (the file holds its secrets: mode 0600)", Flags: []cli.Flag{stageBOutFlag},
			Action: func(c *cli.Context) error {
				k, err := NewStageBKey()
				if err != nil {
					return err
				}
				if err := writeJSON(c.String(stageBOutFlag.Name), k, 0o600); err != nil {
					return err
				}
				fmt.Printf("seal %s\nkeyHash %s\n", k.Seal.Hex(), k.KeyHash.Hex())
				return nil
			},
		},
		{
			Name: "genesis-note", Usage: "the genesis entry of a note and its key (the `notes` list of the `stage-b` section)",
			Flags: []cli.Flag{stageBKeyFlag, stageBChainIDFlag, stageBCommitFlag, stageBOutFlag},
			Action: func(c *cli.Context) error {
				var k StageBKeyFile
				if err := readJSON(c.String(stageBKeyFlag.Name), &k); err != nil {
					return err
				}
				commit, err := parseHash32(c.String(stageBCommitFlag.Name))
				if err != nil {
					return fmt.Errorf("--commit: %w", err)
				}
				n, err := k.GenesisNote(big.NewInt(c.Int64(stageBChainIDFlag.Name)), commit)
				if err != nil {
					return err
				}
				return writeJSON(c.String(stageBOutFlag.Name), n, 0o644)
			},
		},
		{
			Name: "register-calldata", Usage: "the data of a registration transaction, from the prepared registration of the wallet",
			Flags: []cli.Flag{stageBKeyFlag, stageBChainIDFlag, stageBPreparedFlag, stageBOutFlag},
			Action: func(c *cli.Context) error {
				var k StageBKeyFile
				if err := readJSON(c.String(stageBKeyFlag.Name), &k); err != nil {
					return err
				}
				var prep PreparedRegister
				if err := readJSON(c.String(stageBPreparedFlag.Name), &prep); err != nil {
					return err
				}
				data, err := RegisterCalldata(&k, big.NewInt(c.Int64(stageBChainIDFlag.Name)), &prep)
				if err != nil {
					return err
				}
				return os.WriteFile(c.String(stageBOutFlag.Name), []byte(hexutil.Encode(data)+"\n"), 0o644)
			},
		},
	},
}
