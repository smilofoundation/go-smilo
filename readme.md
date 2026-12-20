## Go Smilo

Official Golang implementation of the Smilo protocol. 
[![Travis Build Status](https://travis-ci.org/smilofoundation/go-smilo.svg?branch=master)](https://travis-ci.org/smilofoundation/go-smilo)
[![AppVeyor Build status](https://ci.appveyor.com/api/projects/status/88sf332w7xybiu9i?svg=true)](https://ci.appveyor.com/project/smilofoundation/go-smilo)
[![CircleCI Build status](https://circleci.com/gh/smilofoundation/go-smilo/tree/master.svg?style=svg)](https://circleci.com/gh/smilofoundation/go-smilo/tree/master)
[![GoDoc](https://godoc.org/github.com/smilofoundation/go-smilo/src/blockchain/smilobft?status.svg)](https://godoc.org/github.com/smilofoundation/go-smilo/src/blockchain/smilobft)
[![Go Report Card](https://goreportcard.com/badge/github.com/smilofoundation/go-smilo)](https://goreportcard.com/report/github.com/smilofoundation/go-smilo)
[![coveralls](https://coveralls.io/repos/github/smilofoundation/go-smilo/badge.svg)](https://coveralls.io/github/smilofoundation/go-smilo)
[![codecov](https://codecov.io/gh/smilofoundation/go-smilo/branch/master/graph/badge.svg)](https://codecov.io/gh/smilofoundation/go-smilo)
[![CII Best Practices](https://bestpractices.coreinfrastructure.org/projects/2918/badge)](https://bestpractices.coreinfrastructure.org/projects/2918)
[![Docker Repository on Quay](https://quay.io/repository/smilo/go-smilo/status "Docker Repository on Quay")](https://quay.io/repository/smilo/go-smilo)
[![Downloads](https://img.shields.io/github/downloads/smilofoundation/go-smilo/total.svg)](https://github.com/smilofoundation/go-smilo/releases)
[![Gitter](https://badges.gitter.im/go-smilo/community.svg)](https://gitter.im/go-smilo/community?utm_source=badge&utm_medium=badge&utm_campaign=pr-badge)

![smilo logo](/.github/logo.png)

## Building the source

Building geth requires both a Go (version 1.9 or later) and a C compiler.
You can install them using your favourite package manager.
Once the dependencies are installed, run

    make geth

## Executables

The go-smilo project comes with several wrappers/executables found in the `cmd` directory.

| Command    | Description |
|:----------:|-------------|
| **`geth`** | Our main Smilo CLI client. It is the entry point into the Smilo network (main-, test- or private net), capable of running as a full node (default), archive node (retaining all historical state) or a light node (retrieving data live). It can be used by other processes as a gateway into the Smilo network via JSON RPC endpoints exposed on top of HTTP, WebSocket and/or IPC transports. `geth --help` for command line options. |
| `abigen` | Source code generator to convert Smilo contract definitions into easy to use, compile-time type-safe Go packages. It operates on plain Smilo contract ABIs with expanded functionality if the contract bytecode is also available. However, it also accepts Solidity source files, making development much more streamlined.  |
| `bootnode` | Stripped down version of our Smilo client implementation that only takes part in the network node discovery protocol, but does not run any of the higher level application protocols. It can be used as a lightweight bootstrap node to aid in finding peers in private networks. |
| `evm` | Developer utility version of the EVM (Smilo Virtual Machine) that is capable of running bytecode snippets within a configurable environment and execution mode. Its purpose is to allow isolated, fine-grained debugging of EVM opcodes (e.g. `evm --code 60ff60ff --debug`). |
| `gethrpctest` | Developer utility tool to support our test suite which validates baseline conformity to the Smilo JSON RPC specs. |
| `rlpdump` | Developer utility tool to convert binary RLP dumps (data encoding used by the Smilo protocol both network as well as consensus wise) to user-friendlier hierarchical representation (e.g. `rlpdump --hex CE0183FFFFFFC4C304050583616263`). |
| `swarm`    | Swarm daemon and tools. This is the entry point for the Swarm network. `swarm --help` for command line options and subcommands. |
| `puppeth`    | a CLI wizard that aids in creating a new Smilo network. |
| `smiloutils`    | Smilo Utils is a CLI with useful commands to operate Smilo Blockchain. |
| `extradata`    | Extradata is a CLI with useful commands to generate extradata, fullnodes, vanity, etc. |


## Consensus

The `go-smilo` project comes with a hand full of consensus available for you. 

| Command    | Description |
|:----------:|-------------|
| `SPoRT`      | A modified version of Istanbul consensus, with increased security enforcing a min 66% BFT consensus and mining rewards. |
| `SPoRT DAO`   | A modified version of SPoRT consensus, with Autonity Smart contracts backing the consensus. |
| `Istanbul DAO`   | A modified version of Istanbul consensus, with Autonity Smart contracts backing the consensus. |
| `Tendermint DAO` | A modified version of Tendermint consensus, with Autonity Smart contracts backing the consensus. |
| `QBFT`       | The successor of Istanbul BFT: a fixed set of validators, final blocks, a quorum of ceil(2N/3) and a round change which carries the proof of a prepared block (see [QBFT consensus](docs/qbft.md)). |
| `HotStuff`   | The basic form of HotStuff, one block per height: a leader collects the votes into quorum certificates in three phases, final blocks, a quorum of ceil(2N/3); validators can be voted in and out, BLS certificates from a fork block, evidence of double proposals and votes (see [HotStuff consensus](docs/hotstuff.md)). |
| `ChainedHotStuff` | The chained form of HotStuff: a block in every round, votes to the next leader, the lock and the 3-chain commit of the paper, each validator leads two rounds in a row; fixed validators; see [docs/chainedhotstuff.md](docs/chainedhotstuff.md). |
| `Raft`       | A cluster of one operator: a leader orders the blocks through the Raft log (`go.etcd.io/raft/v3`). **Not Byzantine fault tolerant**; fixed members; see [docs/raft.md](docs/raft.md). |
| `Jolteon`    | A chained BFT engine, with the 2-chain commit of the Jolteon paper: a block in every round, votes to the next leader, timeouts which make a certificate; fixed validators; see [docs/jolteon.md](docs/jolteon.md). |
| `MonadBFT`   | A chained BFT engine of the Jolteon family with tail-forking resistance (a block with f+1 votes is proposed again after a failed view), no-endorsement certificates and speculative commit; fixed validators; see [docs/monadbft.md](docs/monadbft.md). |
| `FastHotStuff` | The Jolteon engine with the view change of Fast-HotStuff: the first timeout goes to the next leader only, who proves with an aggregated QC that it extends the highest QC; the direct-chain 2-commit; fixed validators; see [docs/fasthotstuff.md](docs/fasthotstuff.md). |
| `ZBFT`       | The Tendermint algorithm with open staking in the node (no contract, no operator key), keys which change every term, a committee drawn at random from them, a lottery of proposers, evidence and penalties for keys which sign two things, a beacon for the seed and a social recovery; see [docs/zbft.md](docs/zbft.md) and [the white paper](docs/zbft-whitepaper.md). |
| `Clique`     | A standard version of Clique consensus. |
| `PoW`        | Real proof of work, back after v1.17.11.5 (`pow` genesis key): Ethash, or Etchash (the epoch length of ECIP-1099, as Ethereum Classic has it) from a fork block; an Ethereum chain (`noSmiloPay`, no `isSmilo`); see [docs/pow.md](docs/pow.md). |
| `Ethash`     | The rules of the header and the fakers for chains driven through the Engine API (a `terminalTotalDifficulty` in the genesis) and for tests. Real proof of work is the `pow` key. |

How large a block can be, the genesis key `receiptsLimitBlock`, and what the engines check of the number, gas limit, base fee and coinbase of a block: [docs/block-limits.md](docs/block-limits.md).

### Full node on the main Smilo SPoRT network

By far the most common scenario is people wanting to simply interact with the Smilo Proof of Resource and Time (SPoRT) network:
create accounts; transfer funds; deploy and interact with contracts. For this particular use-case
the user doesn't care about years-old historical data, so we can fast-sync quickly to the current
state of the network. To do so:

```
$ geth --sport console
```

This command will:

 * Start geth in fast sync mode (default, can be changed with the `--syncmode` flag), causing it to
   download more data in exchange for avoiding processing the entire history of the Smilo network,
   which is very CPU intensive.
 * Start up Geth's built-in interactive,
   (via the trailing `console` subcommand) through which you can invoke all official web3 `methods`)
   as well as Geth's own management APIs.
   This tool is optional and if you leave it out you can always attach to an already running Geth instance
   with `geth attach`.

### Fast node on the main Smilo SPoRT network
The second most common scenario is people wanting to simply interact with the Smilo Proof of Resource and Time (SPoRT) network quickly:

To do so:
`geth --sport --syncmode snap --verbosity 3`

### A Full node on the Smilo test network

Transitioning towards developers, if you'd like to play around with creating Smilo contracts, you
almost certainly would like to do that without any real money involved until you get the hang of the
entire system. In other words, instead of attaching to the main network, you want to join the **test**
network with your node, which is fully equivalent to the main network, but with play-Ether only.

```
$ geth --testnet console
```

The `console` subcommand has the exact same meaning as above and they are equally useful on the
testnet too. Please see above for their explanations if you've skipped here.

Specifying the `--testnet` flag, however, will reconfigure your Geth instance a bit:

 * Instead of using the default data directory (`~/.smilo` on Linux for example), Geth will nest
   itself one level deeper into a `testnet` subfolder (`~/.smilo/testnet` on Linux). Note, on OSX
   and Linux this also means that attaching to a running testnet node requires the use of a custom
   endpoint since `geth attach` will try to attach to a production node endpoint by default. E.g.
   `geth attach <datadir>/testnet/geth.ipc`. Windows users are not affected by this.
 * Instead of connecting the main Smilo network, the client will connect to the test network,
   which uses different P2P bootnodes, different network IDs and genesis states.
   
*Note: Although there are some internal protective measures to prevent transactions from crossing
over between the main network and test network, you should make sure to always use separate accounts
for play-money and real-money. Unless you manually move accounts, Geth will by default correctly
separate the two networks and will not make any accounts available between them.*

### Configuration

As an alternative to passing the numerous flags to the `geth` binary, you can also pass a configuration file via:

```
$ geth --config /path/to/your_config.toml
```

To get an idea how the file should look like you can use the `dumpconfig` subcommand to export your existing configuration:

```
$ geth --your-favourite-flags dumpconfig
```

### Programmatically interfacing Geth nodes

As a developer, sooner rather than later you'll want to start interacting with Geth and the Smilo
network via your own programs and not manually through the console. To aid this, Geth has built-in
support for a JSON-RPC based APIs ([standard APIs](https://github.com/ethereum/wiki/wiki/JSON-RPC) and
[Geth specific APIs](https://github.com/ethereum/go-ethereum/wiki/Management-APIs)). These can be
exposed via HTTP, WebSockets and IPC (UNIX sockets on UNIX based platforms, and named pipes on Windows).

The IPC interface is enabled by default and exposes all the APIs supported by Geth, whereas the HTTP
and WS interfaces need to manually be enabled and only expose a subset of APIs due to security reasons.
These can be turned on/off and configured as you'd expect.

HTTP based JSON-RPC API options:

  * `--rpc` Enable the HTTP-RPC server
  * `--rpcaddr` HTTP-RPC server listening interface (default: "localhost")
  * `--rpcport` HTTP-RPC server listening port (default: 8545)
  * `--rpcapi` API's offered over the HTTP-RPC interface (default: "eth,net,web3")
  * `--rpccorsdomain` Comma separated list of domains from which to accept cross origin requests (browser enforced)
  * `--ws` Enable the WS-RPC server
  * `--wsaddr` WS-RPC server listening interface (default: "localhost")
  * `--wsport` WS-RPC server listening port (default: 8546)
  * `--wsapi` API's offered over the WS-RPC interface (default: "eth,net,web3")
  * `--wsorigins` Origins from which to accept websockets requests
  * `--ipcdisable` Disable the IPC-RPC server
  * `--ipcapi` API's offered over the IPC-RPC interface (default: "admin,debug,eth,miner,net,personal,shh,txpool,web3")
  * `--ipcpath` Filename for IPC socket/pipe within the datadir (explicit paths escape it)

You'll need to use your own programming environments' capabilities (libraries, tools, etc) to connect
via HTTP, WS or IPC to a Geth node configured with the above flags and you'll need to speak [JSON-RPC](https://www.jsonrpc.org/specification)
on all transports. You can reuse the same connection for multiple requests!

**Note: Please understand the security implications of opening up an HTTP/WS based transport before
doing so! Hackers on the internet are actively trying to subvert Smilo nodes with exposed APIs!
Further, all browser tabs can access locally running web servers, so malicious web pages could try to
subvert locally available APIs!**

## Contribution

Thank you for considering to help out with the source code! We welcome contributions from
anyone on the internet, and are grateful for even the smallest of fixes!

If you'd like to contribute to go-smilo, please fork, fix, commit and send a pull request
for the maintainers to review and merge into the main code base. If you wish to submit more
complex changes though, our review and merge procedures quick and simple.

Please make sure your contributions adhere to our coding guidelines:

 * Code must adhere to the official Go [formatting](https://golang.org/doc/effective_go.html#formatting) guidelines (i.e. uses [gofmt](https://golang.org/cmd/gofmt/)).
 * Code must be documented adhering to the official Go [commentary](https://golang.org/doc/effective_go.html#commentary) guidelines.
 * Pull requests need to be based on and opened against the `master` branch.
 * Commit messages should be prefixed with the package(s) they modify.
   * E.g. "eth, rpc: make trace configs optional"
   
See also: [Donating](https://github.com/smilofoundation/Wiki/wiki/Donating-to-The-Smilo-Foundation)


## License

The go-smilo library (i.e. all code outside of the `cmd` directory) is licensed under the
[GNU Lesser General Public License v3.0](https://www.gnu.org/licenses/lgpl-3.0.en.html), also
included in our repository in the `COPYING.LESSER` file.

The go-smilo binaries (i.e. all code inside of the `cmd` directory) is licensed under the
[GNU General Public License v3.0](https://www.gnu.org/licenses/gpl-3.0.en.html), also included
in our repository in the `COPYING` file.

![smilo logo](/.github/xsmgopher01.jpg)