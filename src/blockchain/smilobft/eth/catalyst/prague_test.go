package catalyst

import (
	"encoding/json"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/beacon/engine"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// The requests of a payload are the ones of the type byte and the data; they go in order of their type and none is empty.
func TestValidateRequests(t *testing.T) {
	require.NoError(t, validateRequests(nil))
	require.NoError(t, validateRequests([][]byte{{0x00, 0xaa}, {0x01, 0xbb}, {0x02, 0xcc, 0xdd}}))
	require.Error(t, validateRequests([][]byte{{0x00}}), "a request of the type alone")
	require.Error(t, validateRequests([][]byte{{0x01, 0xaa}, {0x00, 0xbb}}), "a wrong order")
	require.Error(t, validateRequests([][]byte{{0x01, 0xaa}, {0x01, 0xbb}}), "twice the same type")
	require.Nil(t, convertRequests(nil))
	require.Equal(t, [][]byte{{1, 2}}, convertRequests([]hexutil.Bytes{{1, 2}}))
}

// The envelope of a payload of the Prague fork has its requests in the JSON as the Engine API says
// (executionRequests, the list of the hex bytes) and takes them back.
func TestExecutionPayloadEnvelopeRequests(t *testing.T) {
	envelope := engine.ExecutionPayloadEnvelope{
		ExecutionPayload: &engine.ExecutableData{BaseFeePerGas: big.NewInt(1), LogsBloom: make([]byte, 256), Transactions: [][]byte{}},
		BlockValue:       big.NewInt(7),
		Requests:         [][]byte{{0x00, 0xaa}, {0x01, 0xbb}},
	}
	data, err := json.Marshal(envelope)
	require.NoError(t, err)
	require.True(t, strings.Contains(string(data), `"executionRequests":["0x00aa","0x01bb"]`), string(data))
	var decoded engine.ExecutionPayloadEnvelope
	require.NoError(t, json.Unmarshal(data, &decoded))
	require.Equal(t, envelope.Requests, decoded.Requests)
	// the payload of a fork before Prague has none
	noRequests := envelope
	noRequests.Requests = nil
	data, err = json.Marshal(noRequests)
	require.NoError(t, err)
	require.True(t, strings.Contains(string(data), `"executionRequests":null`), string(data))
}

// The Engine API of the Prague fork: the payload is built with the requests, handed out with them
// (engine_getPayloadV4) and taken back (engine_newPayloadV4); the other calls refuse it.
func TestPragueEnginePayload(t *testing.T) {
	// the chain is short and has no blocks before the fork: the genesis has the contracts of the fork
	genesis, _ := generateMergeChain(0, true)
	fork := genesis.Timestamp + 5
	genesis.Config.ShanghaiTime, genesis.Config.CancunTime, genesis.Config.PragueTime = &fork, &fork, &fork
	genesis.Config.BlobScheduleConfig = params.DefaultBlobSchedule
	genesis.Alloc[params.BeaconRootsAddress] = types.Account{Balance: common.Big0, Nonce: 1, Code: params.BeaconRootsCode}
	genesis.Alloc[params.HistoryStorageAddress] = types.Account{Balance: common.Big0, Nonce: 1, Code: params.HistoryStorageCode}
	genesis.Alloc[params.WithdrawalQueueAddress] = types.Account{Balance: common.Big0, Nonce: 1, Code: params.WithdrawalQueueCode}
	genesis.Alloc[params.ConsolidationQueueAddress] = types.Account{Balance: common.Big0, Nonce: 1, Code: params.ConsolidationQueueCode}
	n, ethservice := startEthService(t, genesis, nil)
	ethservice.Merger().ReachTTD()
	defer n.Close()
	api := NewConsensusAPI(ethservice)

	parent := ethservice.BlockChain().CurrentHeader()
	beaconRoot := common.Hash{}
	attributes := engine.PayloadAttributes{Timestamp: parent.Time + 5, Withdrawals: []*types.Withdrawal{}, BeaconRoot: &beaconRoot}
	fcState := engine.ForkchoiceStateV1{HeadBlockHash: parent.Hash()}
	// the payload of a chain at the Prague fork is asked for with the version 3 of the forkchoice update
	resp, err := api.ForkchoiceUpdatedV3(fcState, &attributes)
	require.NoError(t, err)
	require.Equal(t, engine.VALID, resp.PayloadStatus.Status)
	require.NotNil(t, resp.PayloadID)

	envelope, err := api.GetPayloadV4(*resp.PayloadID)
	require.NoError(t, err)
	payload := envelope.ExecutionPayload
	require.NotNil(t, envelope.Requests, "a payload of the fork has a (maybe empty) list of requests")
	require.Empty(t, envelope.Requests)
	hashes := []common.Hash{}

	// the other versions of the call do not take it
	status, err := api.NewPayloadV3(*payload, hashes, &beaconRoot)
	require.Error(t, err)
	require.Equal(t, engine.INVALID, status.Status)
	require.Contains(t, err.Error(), "Unsupported fork")
	// and V4 takes only what has all its fields
	_, err = api.NewPayloadV4(*payload, hashes, &beaconRoot, nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "Invalid parameters")
	_, err = api.NewPayloadV4(*payload, hashes, &beaconRoot, []hexutil.Bytes{{0x01}})
	require.Error(t, err, "a request of the type alone")
	// requests which are not the ones of the block
	status, err = api.NewPayloadV4(*payload, hashes, &beaconRoot, []hexutil.Bytes{{0x01, 0xaa}})
	require.NoError(t, err)
	require.Equal(t, engine.INVALID, status.Status)

	// the payload with its requests is valid
	status, err = api.NewPayloadV4(*payload, hashes, &beaconRoot, []hexutil.Bytes{})
	require.NoError(t, err)
	require.Equal(t, engine.VALID, status.Status, "validation error: %v", status.ValidationError)

	// and it becomes the head
	fcState.HeadBlockHash = payload.BlockHash
	resp, err = api.ForkchoiceUpdatedV3(fcState, nil)
	require.NoError(t, err)
	require.Equal(t, engine.VALID, resp.PayloadStatus.Status)
	header := ethservice.BlockChain().CurrentHeader()
	require.NotNil(t, header.RequestsHash)
	require.Equal(t, types.EmptyRequestsHash, *header.RequestsHash)

	require.Nil(t, resp.PayloadID)

	// engine_getBlobsV1: a limit on the request, and null for the blobs which the pool has not
	_, err = api.GetBlobsV1(make([]common.Hash, 129))
	require.Error(t, err)
	got, err := api.GetBlobsV1([]common.Hash{{1}, {2}})
	require.NoError(t, err)
	require.Equal(t, []*engine.BlobAndProofV1{nil, nil}, got)
}
