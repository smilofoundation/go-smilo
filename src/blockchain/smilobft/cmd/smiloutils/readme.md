* Smilo Utils is a collection of useful commands to operate Smilo Blockchain.


1. Cancel a transaction:
`go run src/blockchain/smilobft/cmd/smiloutils/main.go transaction cancel --connection=http://localhost:22000 --transaction=0x3cc9063a308014991f8f83a4135ee28f5f0666b0151c24b1ed6a790c45732884`

2. Up a transaction:
`go run src/blockchain/smilobft/cmd/smiloutils/main.go transaction up --connection=http://localhost:22000 --transaction=0x3cc9063a308014991f8f83a4135ee28f5f0666b0151c24b1ed6a790c45732884`

3. Keys and data of a ZBFT stage B chain (see `docs/runbooks/zbft-stageb-wallet.md`):
`go run src/blockchain/smilobft/cmd/smiloutils/main.go zbftstageb keygen --out key.json` makes a term key (the file holds secrets and is written with mode 0600),
`... zbftstageb genesis-note --key key.json --chain-id 1337 --commit 0x... --out note.json` makes the entry of a genesis note with the proof of possession of the key, and
`... zbftstageb register-calldata --key key.json --chain-id 1337 --prepared prepared.json --out register.hex` makes the data of a registration from the prepared one of the wallet (`stagebwallet register`).

4. The genesis entry of a staker of a ZBFT chain without stage B (the `stakers` list of the `zbft` section), from the files of its node (`geth genAutonityKeys <file>` makes the keys file, `geth genNodeKey <file>` the seal key file):
`go run src/blockchain/smilobft/cmd/smiloutils/main.go zbftstaker genesis-entry --keys keys.prv --staker 0x... --seats 1 --chain-id 1337 --out staker.json` for a chain without terms, and
`... zbftstaker genesis-entry --keys keys.prv --seal-key seal.key --terms --staker-key-out staker-bls.json --staker 0x... --seats 1 --chain-id 1337 --out staker.json` for a chain with terms (the BLS key of the staker is made and its secret is written, mode 0600, to `--staker-key-out`: keep it; the key of the node is then the key of the term 0).
