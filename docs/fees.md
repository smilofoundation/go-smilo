# Fees and SmiloPay

**TLDR:** every transaction on every chain needs SmiloPay. Whether it also costs coin depends on the chain's genesis block. `core/fee_rules_test.go` pins these rules.

## SmiloPay

- A chain can have none: `"noSmiloPay": true` in the chain config of the genesis (see the section at the end).

- Each account has SmiloPay, which grows back over blocks. How much and how fast depends on its coin balance.
- A transaction needs SmiloPay and coin for its whole gas limit up front, at its gas price.
- What is not used comes back, for both.
- It costs gas times price, so a transaction with gas price 0 costs no SmiloPay at all.

## What a transaction costs

Gas used, times gas price. SmiloPay always pays it. Coin depends on the chain:

- **Sport, gas refunded** (`isGasRefunded`): no coin. Gas is free.
- **Sport, gas refunded, failing transaction:** coin, to the block producer.
- **Sport, gas not refunded:** coin, to the block producer.
- **Tendermint, SportDAO or Istanbul with an Autonity contract:** coin, to the contract, which shares it among the stake holders. `isGasRefunded` is ignored.

## Blobs (the Cancun fork)

Only a chain with `cancunTime` in its configuration has blob transactions (EIP-4844); nothing below changes for a chain without it. A blob transaction pays its gas as above, and its blob gas on top: the blob gas of the transaction times the blob gas price of the block (`excessBlobGas` of the header). The blob fee follows the gas fee:

- It is taken with the gas up front, in SmiloPay and in coin, and is never given back: the blobs are paid for whether the transaction succeeds or not.
- **Tendermint, SportDAO or Istanbul with an Autonity contract:** the blob fee goes to the contract with the fee of the gas.
- **Sport, gas refunded:** the blob fee is paid in SmiloPay only, the coin comes back with the deposit of the gas.
- **Everywhere else:** the coin of the blob fee is burned, as EIP-4844 has it.
- A transaction pool refuses a blob transaction whose sender lacks the SmiloPay for the gas and the blob gas at the fee caps.

## Prague (EIP-7702, EIP-7623 and EIP-7691)

Only a chain with `pragueTime` in its configuration (after `cancunTime`) has the Prague rules; nothing below changes for a chain without it. Every gas rule of the fork goes through the payment of gas above: what a transaction uses is paid for in SmiloPay and in coin as before, and the rules change how much it uses.

- **Data floor (EIP-7623):** a transaction uses at least `21000 + 10 * tokens` gas, a byte of data counting 4 tokens when it is not zero and 1 when it is. What it used above its floor is not touched. What it used below, it pays up to the floor: the gas up to the floor is not given back, in SmiloPay and in coin, with the unused gas which is given back. The coin goes where the coin of the gas goes (to the Autonity contract, to the block producer or nowhere on a Sport chain with refunds), and the gas of the block is the floor too. A transaction whose gas limit is below the floor is not valid (`ErrFloorDataGas`, also in the pool). A private transaction has no floor: its data is the hash of the payload, and it pays no gas.
- **Authorizations (EIP-7702):** a set code transaction pays 25000 gas for each authorization (the cost of a new account) on top of the intrinsic gas, and 12500 of it comes back as a refund when the authority exists already (the refund is capped as every refund is), in SmiloPay and coin like any other gas, from its sender: an authority pays nothing for its own authorization. The delegations are written in the public state only. The code of an account which delegates is the designator `0xef0100` and the 20 bytes of the address; a call to it costs the access to its target as well (2600 cold, 100 warm), and it can still send transactions.
- **Private transactions:** a private transaction has the type of a legacy transaction (the signature has the value 37 or 38) and has no authorization list: an `authorizationList` with `privateFor` is refused by the RPC, and the transaction type 4 is never a private one. The private state has no delegations, and the system contracts of the fork are in the public state.
- **Blobs (EIP-7691):** from Prague a block has 9 blobs at most and its target is 6, and the blob gas price changes slower (the update fraction of 5007716). The blob fee is paid as in the section above. `blobSchedule` in the genesis configuration can give both numbers of a fork; a chain without it has the defaults of its forks.
- **System calls:** the system address calls the contracts of the history storage (EIP-2935, at the start of the block), and of the withdrawal queue (EIP-7002) and of the consolidation queue (EIP-7251, at the end, with the deposits of the deposit contract if the chain has `depositContractAddress`). They have no gas price and no fee, pay nothing and cost no SmiloPay. The contracts have to be in the genesis allocation of the chain (`params.HistoryStorageCode` and the others): a chain without them does nothing at these calls. Fees which users pay to the queue contracts are coin of the contract.

## The lowest gas price

- With an Autonity contract, a block can't carry a transaction below the contract's minimum gas price. For Tendermint with the contract of 0.10.1 that is its minimum base fee (`getMinimumBaseFee`, `minBaseFee` of the genesis): go-smilo has no base fee (London is off), the number is a floor on the gas price. A transaction pool checks the minimum when it takes a transaction; one which waits there when the operator raises the minimum stays in the pool and the miner leaves it out.
- Istanbul and SportDAO share the fees at the end of every block, from block 2 on (`performRedistribution` of the contract): what the transactions of the block paid for their gas, which with London is below their fee caps, and for their blobs. Each stake holder gets the share of the fees which matches its stake, rounded down; the remainder stays in the contract. Before `v1.17.11.30` the blob fees were not shared and stayed in the contract; what stayed there is not paid out later. The contract pays each stake holder with `transfer`, which gives a receiver 2300 gas: a stake holder which is a contract that needs more to receive coin makes the block impossible, and the chain stops.
- Sport has no such rule: only each node's transaction pool has a floor. A block producer can include transactions at price 0.
- Private transactions must have gas price 0, so SmiloPay does not limit them. An Autonity chain which takes them needs a minimum gas price of 0. From `v1.17.11.28` a chain with `londonBlock` takes them too: the base fee is not for them.

## Private transactions

Only the parties of a private transaction have its payload, and every node has to agree on the block: the public state, the receipts and the gas used.

- **Gas price and value are 0.** A block with a private transaction which has either is not valid.
- **London:** a private transaction is taken although its price is below the base fee. The block producer gets and pays nothing for it. It adds nothing to the gas used of the header, so private transactions never raise the base fee: a block full of them lowers it as an empty block does.
- **RPC:** a private transaction is a legacy one, on a Smilo chain only. A send with no `gasPrice` gets 0 (`eth_signTransaction` and `personal_signTransaction` ask for it); `maxFeePerGas`, `maxPriorityFeePerGas`, `accessList` and blob fields are refused, and `eth_sendRawPrivateTransaction` takes only a legacy transaction with price and value 0, signed as private or without a chain ID (the node marks that one as private). The checks are made before the payload goes to the vault. The payload is named `data` or `input`; the transaction has the hash of the vault in its place. `eth_signTransaction` does not call the vault: it signs what it is given, so for a private transaction give it the hash.
- **The pool:** a private transaction pays nothing, so a full pool drops it first and takes no new one from a peer.
- **Raw private sends** do not work with Smilo-blackbox (#299): use `eth_sendTransaction`.
- **Block gas:** a private transaction takes its whole gas limit from the gas of the block, on every node, as a public one does, and gives none back (`v1.17.11.32`). So the gas limits of the private transactions of a block and the gas used by its public ones are not more than the gas limit of the block, and a party, which runs a payload up to its gas limit, never runs more than a block of gas. It adds nothing to the gas used of the header and of the receipts (its public receipt has a gas used of 0): the gas limit is room in the block, as the room for a public transaction is, and a private transaction with a limit as large as the block keeps every other transaction out of it. A private transaction pays no gas, so a wallet which sets large limits costs the others room, not coin.
- **The payload is paid as data:** the bytes of the payload cost what the data of a transaction costs (16 gas for a byte which is not zero, 4 for a zero, the words of an init code after Shanghai), taken from the gas the payload runs with, on the parties. The transaction has only the hash, and the vault has no limit of the size, so a node has one: a payload is at most 128 KiB (`private.MaxPayloadSize`, the size which the transaction pool takes for a public transaction). A send of a larger one is refused (`private.ErrPayloadTooLarge`), and a node which finds a larger one in its vault reads at most that much, closes the connection and takes the answer for no payload: for that transaction it is not a party. Every party of a release with the limit has the same one, as it has the same gas rules. A party of an older release has none: it reads and runs a larger payload, and a party of this release does not, so their private states of that transaction differ (the chain does not: the private state is in no header). Upgrade all the parties of a private transaction together. A payload which costs more than the gas limit leaves runs with no gas, the same on every party: code or an init code runs out of gas at its first operation, a call to an account with no code does nothing, and the transaction is valid for every node. Only a party knows: no other node, and no block, depends on it. Give a limit above the intrinsic gas plus the gas of the bytes of the payload plus what it runs.
- **What a node asks its vault:** once for each private transaction it executes, whatever its role: 0.14 to 0.15 ms of a request to a local vault (median, measured on Smilo-blackbox v2-0 and v2-1). A block holds at most about 9,500 private transactions at the intrinsic gas (22,024 with the 64 bytes of a hash) with a gas limit of 210M (the genesis default): about 1.4 s of requests for one pass over such a block. It is bound by the gas of the block, as the number of public transactions is.
- **The public state:** the payload can read it. It can not write it: storage, logs, creation, self-destruct and sending coin fail inside the execution, and whatever else it does to the public state is undone. The nonce of the sender changes. The fee of 0 touches the accounts as the fee of any transaction does: from EIP-158 an empty account which is touched is deleted, and on a chain without it an account of 0 is made for the block producer.
- **A node without a vault** (`PRIVATE_CONFIG` unset or `ignore`) takes the same blocks as the others. Its private state does not have the transaction.
- **A node with a vault needs it running** to take a block with a private transaction, also one it is no party of: it cannot know before it asked. From `v1.17.11.31`, while the vault cannot be reached:
  - the import waits, holds no lock of the chain, warns every 10 seconds, ends when the node is stopped, and goes on when the vault is back. The block is not marked bad.
  - a block producer leaves the private transactions out, and with a vault which hangs, not refuses, it is up to 10 seconds late with each block. A validator does not vote for a block with one; Tendermint and ZBFT do not take it for a fault of the proposer. With more than a third of the validators in that state, a private transaction halts the chain until the vaults are back.
  - Jolteon, chained HotStuff, MonadBFT and Fast-HotStuff check a proposal by importing it: their validator stands still while it waits, and its consensus RPC does not answer.
  - Ctrl-C of `geth import` ends its wait, and `debug_setHead` the wait of a running sync.
  - a validator which needs no private transactions runs with `PRIVATE_CONFIG=ignore`.
- **What the vault answers is believed.** "No payload" (any error status) means the node is no party. A vault whose database fails answers that too, anyone who reaches its public port can delete a payload (Smilo-blackbox#39), and a payload which the vault does not serve in 5 seconds while it serves others counts as none (waiting for it would let whoever made it stop the node). A vault which is down takes the node with it, so who can bring a vault down can stop the node: a vault from before Smilo-blackbox#41 runs out of memory on one crafted push to its public port. Update the vaults, and let only the other parties reach that port. Before `v1.17.11.31` a vault which could not be reached counted as "no party" too, and a node which was started before its vault stayed no party until it was restarted: a private state which went wrong this way is not repaired.

## Simulated calls (`eth_call`, `eth_simulateV1`)

A simulated call runs the same state transition as a transaction, so it pays in SmiloPay like one and gets the same gas used as `eth_call`.

- **No gas price given:** the call is free, whatever the sender has. The base fee of its block is 0.
- **A gas price (or fee cap) given:** the sender needs the SmiloPay and the coin for the gas limit at that price, also in a simulation. A state override can not give SmiloPay (it has no field for it).
- **`eth_simulateV1` with `validation`:** the base fee is the one of the protocol (none before London) and the nonce, the fee cap and the funds are checked as for a block. Without it the base fee is 0 and the nonce is not checked.
- **`eth_simulateV1` runs on the public state only.** A call with `privateFrom`, `privateFor` or `restriction` is refused with a clear error (code -32602). A contract which only exists in the private state is an empty account to it.

## Changes

- Before `v1.9.7.4` a Sport chain with refunds destroyed the coin deposit of unused gas, no chain gave back SmiloPay for unused gas, and a block could carry a private transaction with a gas price, which splits the chain.
- Blocks made before these changes don't replay to the same state.
- Before `v1.17.11.28` a chain with `londonBlock` mined no private transaction, and a private send with no `gasPrice`, with the fee fields of London or with an access list went out as a public one. An older node refuses a block with a private transaction on such a chain: upgrade all nodes together, and expect the private transactions which wait in the pools to be mined at once.
- From `v1.9.7.0` to `v1.17.11.27` a private send which named its payload `input` (not `data`) put the payload **in clear** in the transaction: treat what was sent that way as public.
- Before `v1.17.11.28` a private transaction signed by a signer for a chain ID (`bind.NewKeyedTransactorWithChainID`, `types.SignTx` with an EIP-155 or the latest signer) had another sender than the key: the hash signed and the hash the sender is recovered from differed. And `eth_resend` without `privateFor` replaced a waiting private transaction with a public one.
- Before `v1.17.11.32` a private transaction gave back its whole gas limit to the block but the intrinsic gas of its hash, so a block could carry private transactions with gas limits of many times its own, and a party ran all of them: 20 transactions with a limit of 100M each in a block of 210M took a party 17.5 s (a keccak loop), about ten times what a full block of the same work takes (1.8 s: 210M gas at the 8.7 us per 1000 gas which the same loop took as private gas; computed, not measured on public transactions). Now the gas limits of the private transactions of a block are at most the gas limit of the block. The data of a payload is paid from the gas it runs with now, so a private transaction whose limit is just above its intrinsic gas, which ran its payload with what was left, runs it with no gas, and parties of two releases get another private state for it (the private root is in no header: no split of the chain, but the parties differ: upgrade all nodes of a party together). **A consensus rule changed: a block of an older release whose private transactions have gas limits above its own is not valid, so upgrade all nodes together.** No chain of go-smilo is live.
- Before `v1.17.11.27` the nodes of a network could disagree about a block with a private transaction, and one from any account could stop the chain: the gas it took from the block depended on the vault of the node, and a public contract which it called could send coin on the nodes of the parties only. A block which carries a private transaction with a value is no longer valid. A block in which a payload had changed the public state, which only the parties could accept, replays to another state root: such a chain can not be synced with this release.
- Before `v1.17.11.26` the miner of an Istanbul or SportDAO chain with the Autonity contract did not share the fees, while every import does: with more than one validator, no node imported a block with a fee from another one. A chain of one validator went on, because a validator stores the state which it built: its blocks with fees still can't be imported by any node, so another node can't sync them.

## Staking with the contracts of 0.10.1 and 0.12.0

- Stake is not coin. `bond` takes an amount of the contract's own token (NTN) and no `msg.value`. Coin never leaves the accounts as stake.
- Coin enters the contract as fees (the transaction fees of each block, see above) and goes out at the end of each epoch: a treasury fee to the treasury account, the rest to each validator's liquid contract, which pays the validator's commission to its treasury and keeps the rest for the holders of its liquid token. `TestACGasFeesReachTheContract` follows 6 transfers: what they paid is, to the wei, in the contract and the liquid contracts.
- 0.12.0 pays the validator's own share (its self bonded stake) to its treasury at once, and the delegated part to its liquid contract (rewards are pulled from there). The contract counts each share in a `Rewarded` event: `TestACGasFeesReachTheContract` adds what the contract still holds to the sum of those events.
- **The vote of a validator to the oracle contract is free.** A successful `vote` is refunded in full, the coin and the SmiloPay of the gas it used, and the contract gets nothing from it (`TestOracleVoteIsFree`). A failed vote, any other call, and every contract creation pay as usual.
- SmiloPay of an account depends on its coin balance only. A validator's treasury and a holder of liquid tokens earn SmiloPay on the coin they received, like any account. Bonded NTN earns none.

## Decided, not built yet

- **Staked coin should earn SmiloPay.** Today only the account's coin balance counts, and bonded stake is NTN in the contract, not coin. Two ways, neither built: (1) the SmiloPay of an account also counts its stake, read from the contract's state at each block (needs the contract callable from the state code, and a fixed cost per account); (2) the contract writes it. Either changes the state transition: blocks made before it would not replay. Decide with a simulation of what a validator earns.
- **London and the base fee of 0.10.1.** Autonity runs London with a minimum base fee. go-smilo keeps London off on every chain: this port took the minimum as a floor on the gas price only.

## Chains without SmiloPay (`noSmiloPay`)

**TLDR:** a genesis flag which makes the chain an Ethereum chain as far as fees and state go, for a chain which go-ethereum nodes share. It defaults to off.

- **Fees:** no SmiloPay is needed, taken or given back; the pools and gas estimation do not ask for it. Gas is paid in coin as go-ethereum has it (London on: the base fee is burned, the tip goes to the block producer). Nothing else of the section "What a transaction costs" changes: a chain which also has an Autonity contract, or Sport with refunds, keeps those rules for the coin.
- **State:** the accounts have Ethereum's four fields (nonce, balance, storage root, code hash), in the trie, the snapshot and the snap protocol. The accounts of go-smilo have two more (SmiloPay and the block of its last update), so on a chain with SmiloPay the state roots, and the genesis hash of a genesis with an allocation, are not go-ethereum's. With the flag they are: the mainnet and Rinkeby genesis blocks of this tree have the hashes of Ethereum's (`TestGenesisHashesWithoutSmiloPay`).
- **Header and genesis rules of an Ethereum chain:** the lowest gas limit of a block is go-ethereum's 5000 (`ChainConfig.MinGasLimit`; go-smilo's is 180 million, which refuses every block of an Ethereum network), and `geth init` sets `isSmilo` and `isGasRefunded` off and `isGas` on for such a genesis whatever the file says (a genesis of go-ethereum has none of the three keys, which default to true for go-smilo: free refunded gas would give other balances).
- **For the whole life of the chain:** it is in the genesis config, and a node refuses to start on a chain with blocks if the flag changed (`CheckCompatible`). The encoding is a setting of the process (a node runs one chain): `types.SetPlainAccounts`.
- `core/fee_rules_test.go` (`TestFeeRulesWithoutSmiloPay`) pins the fees.
