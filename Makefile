#!/usr/bin/env bash

.PHONY: geth android ios geth-cross swarm evm all test clean docker-images test-regression test-e2e
.PHONY: geth-linux geth-linux-386 geth-linux-amd64 geth-linux-mips64 geth-linux-mips64le
.PHONY: geth-linux-arm geth-linux-arm-5 geth-linux-arm-6 geth-linux-arm-7 geth-linux-arm64
.PHONY: geth-darwin geth-darwin-386 geth-darwin-amd64
.PHONY: geth-windows geth-windows-386 geth-windows-amd64


COMPANY=Smilo
AUTHOR=go-smilo

DIR = $(shell pwd)
# The regression suite is excluded: it is run by test-regression with its own modfile
PACKAGES = $(shell find ./src -type d -not -path '\./src' -not -path './src/blockchain/regression*')
PACKAGES_ETH = $(shell find src/blockchain/smilobft -type d -not -path '\src/blockchain/smilobft')

SRC_DIR = "src/blockchain/smilobft"


GOBIN = $(shell pwd)/build/bin
GO ?= latest

build: clean
	go build -o go-smilo main.go

vendor-get:
	go get github.com/nomad-software/vend

vendor:
	go mod vendor
	vend

test: clean ## Run tests
	go test ./src/blockchain/smilobft/... -timeout=30m

test-c: clean ## Run tests with coverage
	go test ./src/blockchain/smilobft/... -timeout=30m -cover

zbft-stageb-fixtures: ## Regenerate the test fixtures of ZBFT stage B (proof, key, Poseidon2 vectors, the scenario of the wallet, the mini ceremony key) from its circuit; needs Go 1.26.8
	cd src/blockchain/smilobft/consensus/zbft/stageb/circuit && GOFLAGS=-mod=mod go run ./cmd/gen ../testdata
	cd src/blockchain/smilobft/consensus/zbft/stageb/circuit && GOFLAGS=-mod=mod go run ./cmd/walletvectors ../testdata/wallet_key.json ../testdata/wallet_scenario.json
	cd src/blockchain/smilobft/consensus/zbft/stageb/circuit && ZBFT_CEREMONY_MINI_VECTOR=../../testdata GOFLAGS=-mod=mod go test -count=1 -run TestWriteMiniVector ./ceremony

test-blackbox: clean ## Run tests
	TEST_MODE=blackbox  go test -v -race ./src/blockchain/smilobft/core -test.run TestPrivateTransactionBlackbox

test-e2e: ## Run a tendermint network with blackbox, using real processes (all of it: the targets below together)
	TEST_MODE=blackbox go test -v -count=1 -timeout 240m ./src/blockchain/smilobft/consensus/e2e/

# the same tests in parts, which CI runs as jobs: the live tests of ZBFT stage B (real proofs, several terms, hours together), the other ZBFT tests
# (about 40 minutes), the validator which loses its vault on every engine, a faulty validator of the two HotStuff engines and of Jolteon, Chained HotStuff, Fast-HotStuff and QBFT, the validator votes of the
# chained engines (eight networks, about 35 minutes: with the two of monadbft the rest came to 105 minutes of its 105), and the rest (it was 104 of 105 minutes before the ZBFT tests left it)
test-e2e-main: ## the e2e tests except those of the targets below
	TEST_MODE=blackbox go test -v -count=1 -timeout 105m -skip '^(TestZBFT|TestChainedValidatorVotes|TestAValidatorWhichLosesItsVault|TestHotStuffFaultyValidator|TestChainedEquivocationEvidence|TestFastHotStuffBadProposalEvidence|TestFastHotStuffFaultyValidator|TestMonadBFTBadProposalEvidence|TestMonadBFTTailFork|TestQBFTEquivocationEvidence)' ./src/blockchain/smilobft/consensus/e2e/

test-e2e-zbft: ## the e2e tests of ZBFT except those of stage B
	TEST_MODE=blackbox go test -v -count=1 -timeout 90m -run '^TestZBFT' -skip '^TestZBFTStageB' ./src/blockchain/smilobft/consensus/e2e/

test-e2e-stageb: ## the e2e tests of ZBFT stage B
	TEST_MODE=blackbox go test -v -count=1 -timeout 120m -run '^TestZBFTStageB' ./src/blockchain/smilobft/consensus/e2e/

test-e2e-votes: ## the e2e test of the validator votes of jolteon, chainedhotstuff, fasthotstuff and monadbft (a network for each engine and form)
	TEST_MODE=blackbox go test -v -count=1 -timeout 75m -run '^TestChainedValidatorVotes$$' ./src/blockchain/smilobft/consensus/e2e/

test-e2e-vault: ## the e2e test of a validator which loses its vault, on every engine
	TEST_MODE=blackbox go test -v -count=1 -timeout 45m -run '^TestAValidatorWhichLosesItsVault' ./src/blockchain/smilobft/consensus/e2e/

test-e2e-faulty: ## the e2e tests of a validator of hotstuff, chainedhotstuff, jolteon, fasthotstuff, monadbft or qbft which is faulty (a geth built with the tag faulty)
	TEST_MODE=blackbox go test -v -count=1 -timeout 85m -run '^(TestHotStuffFaultyValidator|TestChainedEquivocationEvidence|TestFastHotStuffBadProposalEvidence|TestFastHotStuffFaultyValidator|TestMonadBFTBadProposalEvidence|TestMonadBFTTailFork|TestQBFTEquivocationEvidence)' ./src/blockchain/smilobft/consensus/e2e/

test-all: clean
	$(foreach pkg,$(PACKAGES),\
		go test $(pkg) -timeout=5m;)

test-race: clean ## Run tests with -race. Note: expected to fail, but look for "DATA RACE" failures specifically
	go test ./src/blockchain/smilobft/... -timeout=5m -race

test-tendermint:
	CONSENSUS_TEST_MODE=tendermint go test ./src/blockchain/smilobft/consensus/test/... --count=1 -timeout 10m -test.run ^TestTendermintSuccess
	CONSENSUS_TEST_MODE=tendermint go test ./src/blockchain/smilobft/consensus/test/... --count=1 -timeout 10m -test.run ^TestTendermintOneMalicious
	CONSENSUS_TEST_MODE=tendermint go test ./src/blockchain/smilobft/consensus/test/... --count=1 -timeout 10m -test.run ^TestTendermintSlowConnections
	CONSENSUS_TEST_MODE=tendermint go test ./src/blockchain/smilobft/consensus/test/... --count=1 -timeout 10m -test.run ^TestTendermintLongRun
	CONSENSUS_TEST_MODE=tendermint go test ./src/blockchain/smilobft/consensus/test/... --count=1 -timeout 10m -test.run ^TestTendermintStopUpToFNodes
test-tendermint-slow:
	CONSENSUS_TEST_MODE=tendermint go test ./src/blockchain/smilobft/consensus/test/... --count=1 -timeout 10m -test.run ^TestCheckFeeRedirectionAndRedistribution
	CONSENSUS_TEST_MODE=tendermint go test ./src/blockchain/smilobft/consensus/test/... --count=1 -timeout 10m -test.run ^TestCheckBlockWithSmallFee
	CONSENSUS_TEST_MODE=tendermint go test ./src/blockchain/smilobft/consensus/test/... --count=1 -timeout 10m -test.run ^TestTendermintStartStopSingleNode
	CONSENSUS_TEST_MODE=tendermint go test ./src/blockchain/smilobft/consensus/test/... --count=1 -timeout 20m -test.run ^TestTendermintStartStopFNodes
	CONSENSUS_TEST_MODE=tendermint go test ./src/blockchain/smilobft/consensus/test/... --count=1 -timeout 20m -test.run ^TestTendermintStartStopFPlusOneNodes
	CONSENSUS_TEST_MODE=tendermint go test ./src/blockchain/smilobft/consensus/test/... --count=1 -timeout 20m -test.run ^TestTendermintStartStopFPlusTwoNodes
docker-images: ## Build the images used by the regression tests
	docker build -t quay.io/smilo/go-smilo:latest .
	docker build --build-arg GO_TAGS=faulty -t quay.io/smilo/go-smilo:regression_test .
	docker build -f build/docker/blackbox.Dockerfile -t quay.io/smilo/smilo-blackbox:latest build/third-party

# The regression suite is a separate repository (go_smilo_regression) cloned into
# src/blockchain/regression. It needs a newer docker client than the vendored one,
# hence its own modfile.
REGRESSION_TEST = go test -mod=mod -modfile=build/regression.mod -count=1 -v -timeout 120m

# The specs compile go-smilo against a copy of the vendored go-ethereum (build/geth-vendored, with
# its own go.mod, named by the replace line of build/regression.mod), not against the upstream
# module: go-smilo freezes packages of it (log, secp256k1, bn256) and takes parts of newer ones.
regression-geth:
	rm -rf build/geth-vendored
	cp -r vendor/github.com/ethereum/go-ethereum build/geth-vendored
	printf 'module github.com/ethereum/go-ethereum\n\ngo 1.22\n' > build/geth-vendored/go.mod

test-regression: docker-images regression-geth ## Run the docker based regression tests
	$(REGRESSION_TEST) ./src/blockchain/regression/functional/
	$(REGRESSION_TEST) ./src/blockchain/regression/smilo/functional/
	$(REGRESSION_TEST) ./src/blockchain/regression/smilo/stageb/
	$(REGRESSION_TEST) ./src/blockchain/regression/tendermint/functional/

lint: lint-eth ## Run linters

lint-eth: clean
	src/blockchain/smilobft/build/env.sh go run ./src/blockchain/smilobft/build/ci.go lint

imports:
	./src/blockchain/smilobft/build/goimports.sh

cover: ## Runs tests on ./src/ with HTML code coverage
	@echo "mode: count" > coverage-all.out
	$(foreach pkg,$(PACKAGES),\
		go test -coverprofile=coverage.out $(pkg);\
		tail -n +2 coverage.out >> coverage-all.out;)

coveralls: ## Runs tests on ./src/ with HTML code coverage
	go get github.com/mattn/goveralls
	@echo "mode: count" > coverage-all.out
	$(foreach pkg,$(PACKAGES),\
		go test -covermode=count -coverprofile=coverage.out $(pkg);\
		tail -n +2 coverage.out >> coverage-all.out;)
	$(GOPATH)/bin/goveralls -coverprofile=coverage-all.out -service=travis-ci -repotoken $(COVERALLS_TOKEN)

doc:
	godoc2md go-smilo/src/model > ./docs/model.md
	godoc2md go-smilo/src/server > ./docs/server.md
	$(foreach pkg,$(PACKAGES_ETH),\
	    rm -rf $(PWD)/docs/$(pkg); mkdir -p $(PWD)/docs/$(pkg); \
		godoc2md  go-smilo/$(pkg) > $(PWD)/docs/$(pkg).md;)

install-linters: ## Install linters
	go get -u github.com/FiloSottile/vendorcheck
	go get -u gopkg.in/alecthomas/gometalinter.v2
	go get -u golang.org/x/tools/cmd/goimports
	go get -u github.com/mattn/goveralls


format:  # Formats the code. Must have goimports installed (use make install-linters).
	# This sorts imports by [stdlib, 3rdpart]
	$(foreach pkg,$(PACKAGES),\
		goimports -w -local go-smilo $(pkg);\
		gofmt -s -w $(pkg);)
	gofmt -s -w main.go
	goimports -w -local go-smilo main.go



# ********* BEGIN GETH BUILD TASKS *********

all:
	src/blockchain/smilobft/build/env.sh go run ./src/blockchain/smilobft/build/ci.go install

eth: clean
	src/blockchain/smilobft/build/env.sh go run ./src/blockchain/smilobft/build/ci.go install

test-eth: eth
	src/blockchain/smilobft/build/env.sh go run src/blockchain/smilobft/build/ci.go test

unlink:
	sudo unlink /usr/local/bin/geth || true

geth-link: unlink eth
	sudo ln -s  /opt/gocode/src/go-smilo/build/bin/geth /usr/local/bin/geth  || true

geth: eth
	@echo "Done building."
	@echo "Run \"$(GOBIN)/geth\" to launch geth."

android:
#	export ANDROID_NDK_HOME=~/Downloads/android-studio/plugins/android-ndk/ # or replace it with your NDK_HOME, see: https://developer.android.com/ndk/guides/index.html
	src/blockchain/smilobft/build/env.sh go run src/blockchain/smilobft/build/ci.go aar --local
	@echo "Done building."
	@echo "Import \"$(GOBIN)/geth.aar\" to use the library."

ios:
	src/blockchain/smilobft/build/env.sh go run src/blockchain/smilobft/build/ci.go xcode --local
	@echo "Done building."
	@echo "Import \"$(GOBIN)/Geth.framework\" to use the library."

clean:
	rm -fr build/_workspace
	rm -fr build/bin

# The devtools target installs tools required for 'go generate'.
# You need to put $GOBIN (or $GOPATH/bin) in your PATH to use 'go generate'.

devtools:
	env GOBIN= go get -u github.com/golang/dep/cmd/dep
	env GOBIN= go get -u golang.org/x/tools/cmd/stringer
	env GOBIN= go get -u github.com/kevinburke/go-bindata/go-bindata
	env GOBIN= go get -u github.com/fjl/gencodec
	env GOBIN= go get -u github.com/golang/protobuf/protoc-gen-go
	env GOBIN= go install ./src/blockchain/smilobft/cmd/abigen
	@type "npm" 2> /dev/null || echo 'Please install node.js and npm'
	@type "solc" 2> /dev/null || echo 'Please install solc'
	@type "protoc" 2> /dev/null || echo 'Please install protoc'

generate:
	src/blockchain/smilobft/build/env.sh go generate go-smilo/src/blockchain/smilobft
	src/blockchain/smilobft/build/env.sh go generate go-smilo/src/blockchain/smilobft/internal/jsre/deps
	src/blockchain/smilobft/build/env.sh go generate ./src/blockchain/smilobft/eth/config.go
	src/blockchain/smilobft/build/env.sh go generate ./src/blockchain/smilobft/eth/tracers/tracers.go
	src/blockchain/smilobft/build/env.sh go generate ./src/blockchain/smilobft/permission/contract/gen/gen.go
	src/blockchain/smilobft/build/env.sh go generate ./src/blockchain/smilobft/...


# Cross Compilation Targets (xgo)
geth-cross: geth-linux geth-darwin android ios
	@echo "Full cross compilation done:"
	@ls -ld $(GOBIN)/geth-*

geth-linux: geth-linux-386 geth-linux-amd64 geth-linux-arm geth-linux-mips64 geth-linux-mips64le
	@echo "Linux cross compilation done:"
	@ls -ld $(GOBIN)/geth-linux-*

geth-linux-386:
	$(SRC_DIR)/build/env.sh go run $(SRC_DIR)/build/ci.go xgo -- --go=$(GO) --targets=linux/386 -v ./$(SRC_DIR)/cmd/geth
	@echo "Linux 386 cross compilation done:"
	@ls -ld $(GOBIN)/geth-linux-* | grep 386

geth-linux-amd64:
	$(SRC_DIR)/build/env.sh go run $(SRC_DIR)/build/ci.go xgo -- --go=$(GO) --targets=linux/amd64 -v ./$(SRC_DIR)/cmd/geth
	@echo "Linux amd64 cross compilation done:"
	@ls -ld $(GOBIN)/geth-linux-* | grep amd64

geth-linux-arm: geth-linux-arm-5 geth-linux-arm-6 geth-linux-arm-7 geth-linux-arm64
	@echo "Linux ARM cross compilation done:"
	@ls -ld $(GOBIN)/geth-linux-* | grep arm

geth-linux-arm-5:
	$(SRC_DIR)/build/env.sh go run $(SRC_DIR)/build/ci.go xgo -- --go=$(GO) --targets=linux/arm-5 -v ./$(SRC_DIR)/cmd/geth
	@echo "Linux ARMv5 cross compilation done:"
	@ls -ld $(GOBIN)/geth-linux-* | grep arm-5

geth-linux-arm-6:
	$(SRC_DIR)/build/env.sh go run $(SRC_DIR)/build/ci.go xgo -- --go=$(GO) --targets=linux/arm-6 -v ./$(SRC_DIR)/cmd/geth
	@echo "Linux ARMv6 cross compilation done:"
	@ls -ld $(GOBIN)/geth-linux-* | grep arm-6

geth-linux-arm-7:
	$(SRC_DIR)/build/env.sh go run $(SRC_DIR)/build/ci.go xgo -- --go=$(GO) --targets=linux/arm-7 -v ./$(SRC_DIR)/cmd/geth
	@echo "Linux ARMv7 cross compilation done:"
	@ls -ld $(GOBIN)/geth-linux-* | grep arm-7

geth-linux-arm64:
	$(SRC_DIR)/build/env.sh go run $(SRC_DIR)/build/ci.go xgo -- --go=$(GO) --targets=linux/arm64 -v ./$(SRC_DIR)/cmd/geth
	@echo "Linux ARM64 cross compilation done:"
	@ls -ld $(GOBIN)/geth-linux-* | grep arm64

geth-linux-mips:
	$(SRC_DIR)/build/env.sh go run $(SRC_DIR)/build/ci.go xgo -- --go=$(GO) --targets=linux/mips --ldflags '-extldflags "-static"' -v ./$(SRC_DIR)/cmd/geth
	@echo "Linux MIPS cross compilation done:"
	@ls -ld $(GOBIN)/geth-linux-* | grep mips

geth-linux-mipsle:
	$(SRC_DIR)/build/env.sh go run $(SRC_DIR)/build/ci.go xgo -- --go=$(GO) --targets=linux/mipsle --ldflags '-extldflags "-static"' -v ./$(SRC_DIR)/cmd/geth
	@echo "Linux MIPSle cross compilation done:"
	@ls -ld $(GOBIN)/geth-linux-* | grep mipsle

geth-linux-mips64:
	$(SRC_DIR)/build/env.sh go run $(SRC_DIR)/build/ci.go xgo -- --go=$(GO) --targets=linux/mips64 --ldflags '-extldflags "-static"' -v ./$(SRC_DIR)/cmd/geth
	@echo "Linux MIPS64 cross compilation done:"
	@ls -ld $(GOBIN)/geth-linux-* | grep mips64

geth-linux-mips64le:
	$(SRC_DIR)/build/env.sh go run $(SRC_DIR)/build/ci.go xgo -- --go=$(GO) --targets=linux/mips64le --ldflags '-extldflags "-static"' -v ./$(SRC_DIR)/cmd/geth
	@echo "Linux MIPS64le cross compilation done:"
	@ls -ld $(GOBIN)/geth-linux-* | grep mips64le

geth-darwin: geth-darwin-386 geth-darwin-amd64
	@echo "Darwin cross compilation done:"
	@ls -ld $(GOBIN)/geth-darwin-*

geth-darwin-386:
	$(SRC_DIR)/build/env.sh go run $(SRC_DIR)/build/ci.go xgo -- --go=$(GO) --targets=darwin/386 -v ./$(SRC_DIR)/cmd/geth
	@echo "Darwin 386 cross compilation done:"
	@ls -ld $(GOBIN)/geth-darwin-* | grep 386

geth-darwin-amd64:
	$(SRC_DIR)/build/env.sh go run $(SRC_DIR)/build/ci.go xgo -- --go=$(GO) --targets=darwin/amd64 -v ./$(SRC_DIR)/cmd/geth
	@echo "Darwin amd64 cross compilation done:"
	@ls -ld $(GOBIN)/geth-darwin-* | grep amd64

geth-windows: geth-windows-386 geth-windows-amd64
	@echo "Windows cross compilation done:"
	@ls -ld $(GOBIN)/geth-windows-*

geth-windows-386:
	$(SRC_DIR)/build/env.sh go run $(SRC_DIR)/build/ci.go xgo -- --go=$(GO) --targets=windows/386 -v ./$(SRC_DIR)/cmd/geth
	@echo "Windows 386 cross compilation done:"
	@ls -ld $(GOBIN)/geth-windows-* | grep 386

geth-windows-amd64:
	$(SRC_DIR)/build/env.sh go run $(SRC_DIR)/build/ci.go xgo -- --go=$(GO) --targets=windows/amd64 -v ./$(SRC_DIR)/cmd/geth
	@echo "Windows amd64 cross compilation done:"
	@ls -ld $(GOBIN)/geth-windows-* | grep amd64




# ********* END GETH BUILD TASKS *********






mockgen:
	mockgen -source=src/blockchain/smilobft/consensus/tendermint/core/core_backend.go -destination=src/blockchain/smilobft/consensus/tendermint/core/backend_mock.go
	mockgen -source=src/blockchain/smilobft/consensus/tendermint/validator/validator_interface.go -destination=src/blockchain/smilobft/consensus/tendermint/validator/validator_mock.go
