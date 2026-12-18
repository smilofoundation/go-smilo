package core

import (
	"bytes"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// withBLS gives the validators of the system BLS keys from the height `from` on, and returns them.
func withBLS(t *testing.T, sys *testSystem, from uint64) []blst.SecretKey {
	t.Helper()
	n := len(sys.backends)
	secrets := make([]blst.SecretKey, n)
	publics := make([]blst.PublicKey, n)
	// the order of the header is not the order of the sorted set: the last validator of the test is its first one
	order := make([]common.Address, n)
	for i := range secrets {
		secret, err := blst.RandKey()
		if err != nil {
			t.Fatal(err)
		}
		at := n - 1 - i
		secrets[i], publics[at], order[at] = secret, secret.PublicKey(), sys.backends[i].address
	}
	domain := blscert.Domain(big.NewInt(1), common.Hash{7})
	sys.certOf = func(id int, number uint64) (*blscert.Committee, error) {
		if number < from {
			return nil, nil
		}
		return &blscert.Committee{Order: order, Keys: publics, Domain: domain, Secret: secrets[id]}, nil
	}
	return secrets
}

// The heights before the block of the certificates have lists of seals, the ones from it on one aggregate and a bitmap of
// a quorum, which verifies with the keys of the validators of the bitmap.
func TestCertificates(t *testing.T) {
	for _, n := range []int{1, 4, 7} {
		sys := newTestSystem(n, 4000)
		withBLS(t, sys, 2)
		sys.start(t)
		for h := int64(1); h <= 3; h++ {
			sys.request(h)
			sys.waitCommits(t, allIDs(n), int(h), 20*time.Second)
		}
		for i, b := range sys.backends {
			for _, c := range b.commits() {
				number := c.proposal.Number().Uint64()
				if number < 2 {
					if len(c.seals) < quorumSize(n) || len(c.seals[0]) != types.BFTExtraSeal {
						t.Fatalf("%d validators, node %d, block %d: %d seals", n, i, number, len(c.seals))
					}
					continue
				}
				if len(c.seals) != 2 || len(c.seals[0]) != 96 || len(c.seals[1]) != (n+7)/8 {
					t.Fatalf("%d validators, node %d, block %d: seals %d", n, i, number, len(c.seals))
				}
				if len(b.evidence) != 0 {
					t.Fatalf("evidence against honest validators: %+v", b.evidence[0])
				}
				cert, _ := sys.certOf(i, number)
				data, err := sealData(c.proposal, new(big.Int).SetUint64(c.round))
				if err != nil {
					t.Fatal(err)
				}
				if _, err := blscert.VerifyAggregate(cert.Keys, cert.Message(data), c.seals[0], c.seals[1], quorumSize(n)); err != nil {
					t.Fatalf("%d validators, node %d, block %d: %v", n, i, number, err)
				}
			}
		}
	}
}

// A validator whose key is not the registered one signs nothing: with one such of four the others decide.
func TestNotTheRegisteredKey(t *testing.T) {
	sys := newTestSystem(4, 500)
	withBLS(t, sys, 1)
	certOf := sys.certOf
	sys.certOf = func(id int, number uint64) (*blscert.Committee, error) {
		c, err := certOf(id, number)
		if id == 3 && c != nil {
			c.Secret = nil
		}
		return c, err
	}
	var votes int
	address := sys.backends[3].address
	sys.setDrop(func(from, to int, msg *message) bool {
		if msg.Code == msgVote && msg.Address == address {
			votes++
		}
		return false
	})
	sys.start(t)
	sys.request(1)
	sys.waitCommits(t, []int{0, 1, 2}, 1, 30*time.Second)
	if votes != 0 {
		t.Fatalf("%d votes of the validator without its key", votes)
	}
}

// The rules of a QC with BLS certificates.
func TestCertificateQC(t *testing.T) {
	f := newFixture(t, 4, 0)
	secrets := withBLS(t, f.sys, 1)
	f.c.cert, _ = f.sys.certOf(0, 1)
	block := f.block(0, 1)
	digest := block.Hash()
	votes := func(phase uint64, ids ...int) map[common.Address][]byte {
		data, err := signData(phase, view(1, 0), block)
		if err != nil {
			t.Fatal(err)
		}
		out := map[common.Address][]byte{}
		for _, i := range ids {
			out[f.sys.backends[i].address] = secrets[i].Sign(f.c.cert.Message(data)).Marshal()
		}
		return out
	}
	for _, phase := range []uint64{phasePrepare, phasePreCommit, phaseCommit} {
		q, err := f.c.certify(phase, digest, votes(phase, 0, 1, 2))
		if err != nil {
			t.Fatal(err)
		}
		if err := f.c.verifyQC(q, block); err != nil {
			t.Fatalf("phase %d: %v", phase, err)
		}
		bad := func(what string, change func(*qc)) {
			t.Helper()
			other := *q
			other.Sigs = [][]byte{common.CopyBytes(q.Sigs[0])}
			other.Signers = common.CopyBytes(q.Signers)
			change(&other)
			if err := f.c.verifyQC(&other, block); err == nil {
				t.Fatalf("phase %d, %s", phase, what)
			}
		}
		bad("another bitmap", func(q *qc) { q.Signers[0] ^= 0x0f })
		bad("no bitmap", func(q *qc) { q.Signers = nil })
		bad("two aggregates", func(q *qc) { q.Sigs = append(q.Sigs, q.Sigs[0]) })
		bad("another phase", func(q *qc) { q.Phase = q.Phase%3 + 1 })
		bad("another view", func(q *qc) { q.View = view(1, 1) })
		two, err := f.c.certify(phase, digest, votes(phase, 0, 1))
		if err != nil {
			t.Fatal(err)
		}
		if err := f.c.verifyQC(two, block); err == nil {
			t.Fatalf("phase %d: two of four are a certificate", phase)
		}
	}
	// a list of signatures is no certificate here, and a certificate none before the block
	f.c.cert = nil
	list := &qc{Phase: phasePrepare, View: view(1, 0), Digest: digest, Sigs: [][]byte{f.sig(0, phasePrepare, 0, block), f.sig(1, phasePrepare, 0, block), f.sig(2, phasePrepare, 0, block)}}
	if err := f.c.verifyQC(list, block); err != nil {
		t.Fatalf("a list before the block: %v", err)
	}
	list.Signers = []byte{7}
	if err := f.c.verifyQC(list, block); err == nil {
		t.Fatal("a list with a bitmap")
	}
}

// A certificate of before the bitmap (a list of signatures, in messages and in the safety data) decodes as before, and one
// without a bitmap is written the same way, so that nodes of the release before read it.
func TestCertificateWithoutBitmapKeepsItsForm(t *testing.T) {
	old := []interface{}{phasePrepare, view(3, 1), common.Hash{5}, [][]byte{{1, 2}, {3}}}
	b, err := rlpEncode(old)
	if err != nil {
		t.Fatal(err)
	}
	var q qc
	if err := rlp.DecodeBytes(b, &q); err != nil {
		t.Fatal(err)
	}
	if q.Phase != phasePrepare || q.View.Round.Int64() != 1 || len(q.Sigs) != 2 || q.Signers != nil {
		t.Fatalf("%+v", q)
	}
	again, err := rlpEncode(&q)
	if err != nil || !bytes.Equal(again, b) {
		t.Fatalf("written another way: %x, %x, %v", again, b, err)
	}
}

// The leader takes a BLS vote only with the signature of its sender's key over this vote: a bad one in the aggregate would
// make the certificate, or the header, invalid for everyone.
func TestCertificateBadVote(t *testing.T) {
	f := newFixture(t, 4, 0)
	secrets := withBLS(t, f.sys, 1)
	// the node under test has to lead the view
	for i := range f.sys.backends {
		if f.sys.backends[i].address == f.c.valSet.GetProposer().Address() {
			f.c = f.sys.backends[i].engine
			f.c.valSet = f.sys.backends[i].vset
			f.c.valSet.CalcProposer(common.Address{}, 0)
			f.c.voted = votedRecord{Height: 1}
		}
	}
	f.c.cert, _ = f.sys.certOf(f.leader(), 1)
	b := f.block(0, 1)
	f.c.current = newViewState(view(1, 0), nil)
	f.c.current.setProposal(b)
	f.c.votes, f.c.qcSent = map[uint64]map[common.Address][]byte{}, map[uint64]bool{}
	f.c.state = StateVotedPrepare
	f.c.proposer.Store(true)
	sign := func(i int, phase uint64) []byte {
		data, err := signData(phase, view(1, 0), b)
		if err != nil {
			t.Fatal(err)
		}
		return secrets[i].Sign(f.c.cert.Message(data)).Marshal()
	}
	for what, signature := range map[string][]byte{
		"the key of another validator": sign(2, phasePrepare),
		"the vote of another phase":    sign(1, phasePreCommit),
		"a list signature":             f.sig(1, phasePrepare, 0, b),
		"nothing":                      nil,
	} {
		m, src := f.voteMessage(1, phasePrepare, 0, b, signature)
		if err := f.c.handleVote(m, src); !errors.Is(err, errInvalidVoteSignature) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if len(f.c.votes[phasePrepare]) != 0 {
		t.Fatalf("%d bad votes counted", len(f.c.votes[phasePrepare]))
	}
	m, src := f.voteMessage(1, phasePrepare, 0, b, sign(1, phasePrepare))
	if err := f.c.handleVote(m, src); err != nil || len(f.c.votes[phasePrepare]) != 1 {
		t.Fatalf("a good vote: %v, %d counted", err, len(f.c.votes[phasePrepare]))
	}
}
