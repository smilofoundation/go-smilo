// stagebwallet makes the proofs of a holder of a ZBFT stage B chain, away from the node: it reads the public data of the chain over RPC,
// proves with the proving keys of the ceremony and writes the data of the transaction. It never sends a transaction and never gives a
// node a note, a nullifier or a seat (docs/runbooks/zbft-stageb-wallet.md).
//
//	stagebwallet genesis-seat -seat-size N (-key key.json | -no-key) -note-out seat.json -out commit.txt
//	stagebwallet fetch       -rpc URL -out chain.json
//	stagebwallet deposit     -chain chain.json -keys DIR -origin ADDR -nonce N [-index I] -note-out seat.json -out tx.hex
//	stagebwallet register    -chain chain.json -keys DIR -note seat.json -key key.json -term T -relayer ADDR [-count N] -note-out new.json -out prepared.json
//	stagebwallet exit        -chain chain.json -keys DIR -note seat.json -relayer ADDR [-count N] -note-out value.json -out tx.hex
//	stagebwallet bond        -chain chain.json -keys DIR -note value.json -relayer ADDR [-count N] -note-out seat.json -change-out value.json -out tx.hex
//	stagebwallet unshield    -chain chain.json -keys DIR -note value.json -amount N -to ADDR -relayer ADDR [-count N] -note-out value.json -out tx.hex
//
// A note file holds a secret: it is written with mode 0600 and never overwritten. The prepared registration goes to
// `smiloutils zbftstageb register-calldata`, which adds the key and its two proofs.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"os"
	"strings"
	"time"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"

	"go-smilo-stageb-circuit/wallet"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "stagebwallet:", err)
		os.Exit(1)
	}
}

// noteFile is a note on disk: a seat or a value note.
type noteFile struct {
	Seat  *wallet.Seat  `json:"seat,omitempty"`
	Value *wallet.Value `json:"value,omitempty"`
}

func run(argv []string, w io.Writer) error {
	if len(argv) == 0 {
		return errors.New("usage: stagebwallet fetch|deposit|register|exit|bond|unshield ... (see the comment of the command)")
	}
	cmd, args := argv[0], argv[1:]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		rpcURL   = fs.String("rpc", "", "the HTTP JSON-RPC endpoint of a node")
		timeout  = fs.Duration("timeout", 30*time.Minute, "fetch: the time the whole read may take (a node which keeps answering is not waited for for ever)")
		chainF   = fs.String("chain", "", "the chain file (fetch)")
		keys     = fs.String("keys", "", "the directory with <circuit>.pk of the ceremony")
		out      = fs.String("out", "", "the file to write")
		noteIn   = fs.String("note", "", "the note to spend")
		noteOut  = fs.String("note-out", "", "the file for the new note")
		changeF  = fs.String("change-out", "", "the file for the change note (bond)")
		keyF     = fs.String("key", "", "the key file of smiloutils zbftstageb keygen (only the key hash is read)")
		relayerS = fs.String("relayer", "", "the address which sends the transaction")
		originS  = fs.String("origin", "", "the address which sends the deposit")
		toS      = fs.String("to", "", "the address to pay (unshield)")
		seatSize = fs.String("seat-size", "", "the seat size of the genesis, decimal (genesis-seat)")
		amountS  = fs.String("amount", "", "the amount to pay (unshield), decimal")
		nonce    = fs.Uint64("nonce", 0, "the nonce of the transaction (deposit)")
		index    = fs.Uint64("index", 0, "the number of deposits before this one in the transaction")
		term     = fs.Uint64("term", 0, "the term of the new key (register)")
		count    = fs.Uint64("count", 0, "prove at the root of the first N leaves (0 = all)")
		noKey    = fs.Bool("no-key", false, "genesis-seat: a seat which holds no key (it sits out the term 0 and registers later; the genesis entry is the commitment alone)")
	)
	if err := fs.Parse(args); err != nil {
		return err
	}
	need := func(name, v string) error {
		if v == "" {
			return fmt.Errorf("-%s is needed", name)
		}
		return nil
	}

	if cmd == "genesis-seat" {
		// a seat of the genesis: a new secret, the key of the term 0, the seat size, born in the term 0. Its commitment goes to
		// `smiloutils zbftstageb genesis-note`, which makes the proof of possession of the key over it.
		if err := firstErr(need("seat-size", *seatSize), need("note-out", *noteOut), need("out", *out)); err != nil {
			return err
		}
		if *noKey == (*keyF != "") {
			return errors.New("genesis-seat: give -key (a seat with the key of the term 0) or -no-key (a seat with none), not both and not neither")
		}
		if _, ok := new(big.Int).SetString(*seatSize, 10); !ok {
			return fmt.Errorf("-seat-size %q is not a decimal number", *seatSize)
		}
		var kh fr.Element
		if !*noKey {
			var k struct {
				KeyHash string `json:"keyHash"`
			}
			if err := readJSON(*keyF, &k); err != nil {
				return err
			}
			var err error
			if kh, err = wallet.ParseElem(k.KeyHash); err != nil {
				return fmt.Errorf("key hash: %w", err)
			}
		}
		nk, err := newSecret()
		if err != nil {
			return err
		}
		rho, err := newSecret()
		if err != nil {
			return err
		}
		seat := &wallet.Seat{Nk: wallet.Hex(nk), Rho: wallet.Hex(rho), Bal: *seatSize, Kh: [2]string{wallet.Hex(kh), ""}}
		if *noKey {
			seat.Kh = [2]string{}
		}
		commit, err := seat.Commit()
		if err != nil {
			return err
		}
		if err := writeJSON(*noteOut, &noteFile{Seat: seat}, 0o600); err != nil {
			return err
		}
		fmt.Fprintf(w, "commitment %s\n", wallet.Hex(commit))
		return writeNew(*out, []byte(wallet.Hex(commit)+"\n"), 0o644)
	}

	if cmd == "fetch" {
		if err := firstErr(need("rpc", *rpcURL), need("out", *out)); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), *timeout)
		defer cancel()
		c, err := wallet.NewClient(*rpcURL).Fetch(ctx)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "fetched %d notes and %d judged terms; the node knows the root as one a proof may name\n", len(c.Notes), c.JudgedCount)
		return writeJSON(*out, c, 0o644)
	}

	if err := firstErr(need("chain", *chainF), need("keys", *keys), need("out", *out)); err != nil {
		return err
	}
	var chain wallet.Chain
	if err := readJSON(*chainF, &chain); err != nil {
		return err
	}
	relayer, err := addr(*relayerS)
	if cmd != "deposit" && err != nil {
		return fmt.Errorf("-relayer: %w", err)
	}
	circuitOf := map[string]string{"deposit": "deposit", "register": "register", "exit": "exit", "bond": "bond", "unshield": "unshield"}
	name, ok := circuitOf[cmd]
	if !ok {
		return fmt.Errorf("unknown command %q", cmd)
	}
	prover, err := wallet.NewProver(*keys, name)
	if err != nil {
		return err
	}
	readNote := func() (*noteFile, error) {
		if err := need("note", *noteIn); err != nil {
			return nil, err
		}
		var n noteFile
		return &n, readJSON(*noteIn, &n)
	}
	switch cmd {
	case "deposit":
		origin, err := addr(*originS)
		if err != nil {
			return fmt.Errorf("-origin: %w", err)
		}
		if err := need("note-out", *noteOut); err != nil {
			return err
		}
		nk, err := newSecret()
		if err != nil {
			return err
		}
		res, err := prover.ProveDeposit(&chain, nk, origin, *nonce, *index)
		if err != nil {
			return err
		}
		if err := writeJSON(*noteOut, &noteFile{Seat: res.Seat}, 0o600); err != nil {
			return err
		}
		return writeTx(*out, w, res)
	case "register":
		n, err := readNote()
		if err != nil {
			return err
		}
		if n.Seat == nil {
			return errors.New("the note is not a seat")
		}
		if err := firstErr(need("key", *keyF), need("note-out", *noteOut)); err != nil {
			return err
		}
		var k struct {
			KeyHash string `json:"keyHash"`
		}
		if err := readJSON(*keyF, &k); err != nil {
			return err
		}
		kh, err := wallet.ParseElem(k.KeyHash)
		if err != nil {
			return fmt.Errorf("key hash: %w", err)
		}
		res, prep, err := prover.ProveRegister(&chain, n.Seat, wallet.NewKey{KeyHash: kh, Term: *term}, relayer, *count)
		if err != nil {
			return err
		}
		if err := writeJSON(*noteOut, &noteFile{Seat: res.Seat}, 0o600); err != nil {
			return err
		}
		fmt.Fprintf(w, "nullifier %s\nnew note written to %s\n", res.Nullifier, *noteOut)
		return writeJSON(*out, prep, 0o644)
	case "exit":
		n, err := readNote()
		if err != nil {
			return err
		}
		if n.Seat == nil {
			return errors.New("the note is not a seat")
		}
		if err := need("note-out", *noteOut); err != nil {
			return err
		}
		res, err := prover.ProveExit(&chain, n.Seat, relayer, *count)
		if err != nil {
			return err
		}
		if err := writeJSON(*noteOut, &noteFile{Value: res.Value}, 0o600); err != nil {
			return err
		}
		return writeTx(*out, w, res)
	case "bond":
		n, err := readNote()
		if err != nil {
			return err
		}
		if n.Value == nil {
			return errors.New("the note is not a value note")
		}
		if err := firstErr(need("note-out", *noteOut), need("change-out", *changeF)); err != nil {
			return err
		}
		res, err := prover.ProveBond(&chain, n.Value, relayer, *count)
		if err != nil {
			return err
		}
		if err := writeJSON(*noteOut, &noteFile{Seat: res.Seat}, 0o600); err != nil {
			return err
		}
		if err := writeJSON(*changeF, &noteFile{Value: res.Value}, 0o600); err != nil {
			return err
		}
		return writeTx(*out, w, res)
	case "unshield":
		n, err := readNote()
		if err != nil {
			return err
		}
		if n.Value == nil {
			return errors.New("the note is not a value note")
		}
		if err := firstErr(need("note-out", *noteOut), need("amount", *amountS), need("to", *toS)); err != nil {
			return err
		}
		amount, ok := new(big.Int).SetString(*amountS, 10)
		if !ok {
			return fmt.Errorf("-amount %q is not a decimal number", *amountS)
		}
		to, err := addr(*toS)
		if err != nil {
			return fmt.Errorf("-to: %w", err)
		}
		res, err := prover.ProveUnshield(&chain, n.Value, amount, to, relayer, *count)
		if err != nil {
			return err
		}
		if err := writeJSON(*noteOut, &noteFile{Value: res.Value}, 0o600); err != nil {
			return err
		}
		return writeTx(*out, w, res)
	}
	return fmt.Errorf("unknown command %q", cmd)
}

func writeTx(path string, w io.Writer, res *wallet.Result) error {
	fmt.Fprintf(w, "nullifier %s\nroot %s\n", res.Nullifier, res.NoteRoot)
	return writeNew(path, []byte("0x"+hex.EncodeToString(res.Calldata())+"\n"), 0o644)
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

func addr(s string) ([20]byte, error) {
	var a [20]byte
	b, err := hex.DecodeString(strings.TrimPrefix(s, "0x"))
	if err != nil || len(b) != 20 {
		return a, fmt.Errorf("%q is not an address", s)
	}
	copy(a[:], b)
	return a, nil
}

// newSecret makes a secret of the field from the randomness of the system (48 bytes reduced: the bias is 2^-128).
func newSecret() (fr.Element, error) {
	var b [48]byte
	var e fr.Element
	if _, err := rand.Read(b[:]); err != nil {
		return e, err
	}
	e.SetBytes(b[:])
	if e.IsZero() {
		return newSecret()
	}
	return e, nil
}

func readJSON(path string, v interface{}) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func writeJSON(path string, v interface{}, mode os.FileMode) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	return writeNew(path, append(b, '\n'), mode)
}

// writeNew writes a file which does not exist: a note or a transaction is never overwritten (the old note may be the only copy of a secret).
func writeNew(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
