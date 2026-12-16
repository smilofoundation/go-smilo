* Smilo Utils is a collection of useful commands to operate Smilo Blockchain.


1. Cancel a transaction:
`go run src/blockchain/smilobft/cmd/smiloutils/main.go transaction cancel --connection=http://localhost:22000 --transaction=0x3cc9063a308014991f8f83a4135ee28f5f0666b0151c24b1ed6a790c45732884`

2. Up a transaction:
`go run src/blockchain/smilobft/cmd/smiloutils/main.go transaction up --connection=http://localhost:22000 --transaction=0x3cc9063a308014991f8f83a4135ee28f5f0666b0151c24b1ed6a790c45732884`

3. Keys and data of a ZBFT stage B chain (see `docs/runbooks/zbft-stageb-wallet.md`):
`go run src/blockchain/smilobft/cmd/smiloutils/main.go zbftstageb keygen --out key.json` makes a term key (the file holds secrets and is written with mode 0600),
`... zbftstageb genesis-note --key key.json --chain-id 1337 --commit 0x... --out note.json` makes the entry of a genesis note with the proof of possession of the key, and
`... zbftstageb register-calldata --key key.json --chain-id 1337 --prepared prepared.json --out register.hex` makes the data of a registration from the prepared one of the wallet (`stagebwallet register`).
