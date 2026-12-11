**TLDR:** go-ethereum 1.9.15, the eighth step. New EVM features for Ethereum's YoloV1 test fork, which stay off. Old config files keep loading. No consensus rule changes.

## From go-ethereum

- EIP-2315 (subroutines) and the BLS12-381 precompiles, active only from `yoloV1Block`. No go-smilo preset sets it.
- The websocket server pings idle connections.
- Shutting down interrupts a running block insertion.
- Discovery v4's encoding moves to `p2p/discover/v4wire`.
- The console's prompter moves to `console/prompt`. `gopsutil` replaces `gosigar`.

## Config files

- The external signer's setting had a wrong tag, and every `dumpconfig` so far wrote it as `omitempty`. 1.9.15 corrects the tag, and a node with such a file would have stopped: `field 'omitempty' is not defined`.
- The old key is still read. Config files of `v1.9.7.4` and `v1.9.14.0` are kept as tests.

## A fault of earlier releases

- The header chain was given an interrupt which never fired, since the Autonity 0.6.0 port. It now gets the real one, as in go-ethereum and Autonity.

## Kept as go-smilo has it

- Ethereum's YoloV1 network: no `--yolov1`, genesis or bootnodes.
- DNS discovery has no default trees.
- The precompiles of the Autonity contract.
- `accounts/abi` and the light client (`les`).

## Fix taken from 1.9.16

- `0c8292898`: the BLS multi exponentiation discount.

## Tests

- Old config files load, and the old signer key is read. Both fail without the fix.
- The `--dev` test has more room within its time limit. It failed once on a loaded machine.

## Checked

- Unit tests, the byzantine validator tests, end to end and all 41 Docker specs.
- Networks of `v1.9.14.0` and this branch, two nodes each, run Sport and Tendermint, private and failing transactions included.
