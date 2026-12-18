package src

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/urfave/cli/v2"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/crypto/autcrypto"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

// The genesis entry of a staker of a ZBFT chain (stage A): the address, the seats, the BLS key of the staker with its proof of possession and,
// for a chain with terms, the key of the term 0 with its two proofs (a proof of possession of its BLS key and the signature of its seal key
// over the same message). The node keys are the files the node reads: the keys file of `geth genAutonityKeys` (a node key and a BLS key,
// `--autonitykeys`) and the seal key file (`--zbft.sealkey`, a file of the hex of a secp256k1 key, as `geth genNodeKey` writes it).

// StakerEntry makes the entry of the genesis `stakers` list. Without terms the BLS key of the keys file is the key of the staker (the
// committee is made of the stakers). With terms the key of the keys file is the key of the term 0 and the staker has a BLS key of its own,
// which is made here and returned (its secret is the staker's: the chain does not ask for it again, but nothing else can make a new proof
// for it).
func StakerEntry(chainID *big.Int, staker common.Address, seats uint64, keysFile, sealFile string, terms bool) (*params.ZBFTStaker, blst.SecretKey, error) {
	if seats == 0 {
		return nil, nil, errors.New("a staker has at least one seat")
	}
	_, termBLS, err := autcrypto.LoadAutonityKeys(keysFile)
	if err != nil {
		return nil, nil, fmt.Errorf("the keys file: %w", err)
	}
	stakerBLS := termBLS
	if terms {
		if stakerBLS, err = blst.RandKey(); err != nil {
			return nil, nil, err
		}
	}
	pub := stakerBLS.PublicKey().Marshal()
	entry := &params.ZBFTStaker{
		Address: staker, Seats: seats, ConsensusKey: pub,
		POP: stakerBLS.POPProof(staking.POPMessage(chainID, staker, pub)).Marshal(),
	}
	if !terms {
		return entry, nil, nil
	}
	seal, err := crypto.LoadECDSA(sealFile)
	if err != nil {
		return nil, nil, fmt.Errorf("the seal key file: %w", err)
	}
	sealAddr, tpub := crypto.PubkeyToAddress(seal.PublicKey), termBLS.PublicKey().Marshal()
	msg := staking.TermKeyMessage(chainID, 0, staker, sealAddr, tpub)
	sig, err := crypto.Sign(crypto.Keccak256(msg), seal)
	if err != nil {
		return nil, nil, err
	}
	entry.TermKeys = []params.ZBFTTermKey{{Seal: sealAddr, BLS: tpub, POP: termBLS.POPProof(msg).Marshal(), SealSig: sig}}
	return entry, stakerBLS, nil
}

var (
	stakerKeysFlag   = &cli.StringFlag{Name: "keys", Usage: "the keys file of the node (geth genAutonityKeys)", Required: true}
	stakerSealFlag   = &cli.StringFlag{Name: "seal-key", Usage: "the seal key file of the node (a chain with terms; geth genNodeKey)"}
	stakerAddrFlag   = &cli.StringFlag{Name: "staker", Usage: "the address of the staker (it holds the seats and gets the fees)", Required: true}
	stakerSeatsFlag  = &cli.Uint64Flag{Name: "seats", Usage: "the seats of the staker", Value: 1}
	stakerTermsFlag  = &cli.BoolFlag{Name: "terms", Usage: "the chain has terms (term-length above 0): the keys file holds the key of the term 0"}
	stakerSecretFlag = &cli.StringFlag{Name: "staker-key-out", Usage: "with --terms: the file for the BLS secret of the staker (mode 0600)"}
)

// StakerCommand is `zbftstaker`: the genesis entry of a staker of a ZBFT chain without stage B.
var StakerCommand = &cli.Command{
	Name:  "zbftstaker",
	Usage: "the genesis entry of a staker of a ZBFT chain (the `stakers` list of the `zbft` section)",
	Subcommands: []*cli.Command{{
		Name: "genesis-entry", Usage: "the entry of one staker, from the keys files of its node",
		Flags: []cli.Flag{stakerKeysFlag, stakerSealFlag, stakerAddrFlag, stakerSeatsFlag, stakerTermsFlag, stakerSecretFlag, stageBChainIDFlag, stageBOutFlag},
		Action: func(c *cli.Context) error {
			if !common.IsHexAddress(c.String(stakerAddrFlag.Name)) {
				return errors.New("--staker is not an address")
			}
			terms := c.Bool(stakerTermsFlag.Name)
			if terms && c.String(stakerSealFlag.Name) == "" {
				return errors.New("--terms needs --seal-key")
			}
			if terms && c.String(stakerSecretFlag.Name) == "" {
				return errors.New("--terms needs --staker-key-out: the BLS secret of the staker is made here and must be kept")
			}
			entry, secret, err := StakerEntry(big.NewInt(c.Int64(stageBChainIDFlag.Name)), common.HexToAddress(c.String(stakerAddrFlag.Name)),
				c.Uint64(stakerSeatsFlag.Name), c.String(stakerKeysFlag.Name), c.String(stakerSealFlag.Name), terms)
			if err != nil {
				return err
			}
			if terms {
				if err := writeJSON(c.String(stakerSecretFlag.Name), map[string]interface{}{
					"staker": entry.Address, "bls": hexutil.Encode(entry.ConsensusKey), "blsKey": hexutil.Encode(secret.Marshal())}, 0o600); err != nil {
					return err
				}
			}
			return writeJSON(c.String(stageBOutFlag.Name), entry, 0o644)
		},
	}},
}
