package circuit

import "github.com/consensys/gnark-crypto/ecc/bn254/fr"

// The hash of the circuits, for the wallet (package wallet): the same function the witnesses of the tests use.

// Hash is the hash of a list: it starts at zero and folds the compression over the elements (the first is a domain tag).
func Hash(in ...fr.Element) fr.Element { return hf(in...) }

// Compress is the compression of the trees.
func Compress(l, r fr.Element) fr.Element { return compress(l, r) }
