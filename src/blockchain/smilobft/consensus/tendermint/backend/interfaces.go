package backend

import "go-smilo/src/blockchain/smilobft/consensus"

// The node asks an engine at run time (a type assertion) whether it handles peer messages,
// whether it is a BFT engine and whether it syncs peers: an engine which no longer matches an
// interface is not an error of the compiler, it silently stops receiving the messages of its
// peers. These lines turn it into one.
var (
	_ consensus.Handler = (*Backend)(nil)
	_ consensus.BFT     = (*Backend)(nil)
	_ consensus.Syncer  = (*Backend)(nil)
)
