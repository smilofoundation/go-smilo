package ethapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/rpc"
)

// eth_simulateV1 and eth_call over the RPC server, with the JSON of a client: the request is decoded as the
// specification has it, and the overrides of eth_call take the old and the new names.
func TestSimulateV1OverRPC(t *testing.T) {
	server := rpc.NewServer()
	if err := server.RegisterName("eth", NewBlockChainAPI(newSimBackendMock(false))); err != nil {
		t.Fatal(err)
	}
	client := rpc.DialInProc(server)
	defer client.Close()

	var res []struct {
		Number string `json:"number"`
		Miner  string `json:"miner"`
		Calls  []struct {
			ReturnData string `json:"returnData"`
			GasUsed    string `json:"gasUsed"`
			Status     string `json:"status"`
		} `json:"calls"`
	}
	request := `{"blockStateCalls":[
		{"blockOverrides":{"feeRecipient":"0xee00000000000000000000000000000000000001","time":"0x64"},
		 "stateOverrides":{"0xcc00000000000000000000000000000000000001":{"balance":"0x1388"}},
		 "calls":[{"from":"0xaa00000000000000000000000000000000000001","to":"0xcc00000000000000000000000000000000000001","value":"0x1"},
		          {"from":"0xaa00000000000000000000000000000000000001","to":"0xcc00000000000000000000000000000000000003"}]}
	]}`
	var opts json.RawMessage = json.RawMessage(request)
	if err := client.CallContext(context.Background(), &res, "eth_simulateV1", opts, "latest"); err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].Number != "0xb" || !strings.EqualFold(res[0].Miner, simFeeTo.Hex()) || len(res[0].Calls) != 2 {
		t.Fatalf("result %+v", res)
	}
	if res[0].Calls[0].Status != "0x1" || !strings.HasSuffix(res[0].Calls[0].ReturnData, "1389") {
		t.Errorf("first call %+v", res[0].Calls[0])
	}
	if want := common.HexToHash(simFeeTo.Hex()).Hex(); res[0].Calls[1].ReturnData != want {
		t.Errorf("COINBASE %s, want %s", res[0].Calls[1].ReturnData, want)
	}

	// eth_call: the old and the new names of the block overrides
	for _, name := range []string{"coinbase", "feeRecipient"} {
		var out string
		call := map[string]string{"from": simSender.Hex(), "to": simCoinbase.Hex()}
		over := map[string]string{name: simFeeTo.Hex()}
		if err := client.CallContext(context.Background(), &out, "eth_call", call, "latest", nil, over); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if want := strings.ToLower(common.HexToHash(simFeeTo.Hex()).Hex()); out != want {
			t.Errorf("%s: COINBASE %s, want %s", name, out, want)
		}
	}
	// both names of a field: refused
	var out string
	call := map[string]string{"from": simSender.Hex(), "to": simCoinbase.Hex()}
	over := map[string]string{"coinbase": simFeeTo.Hex(), "feeRecipient": simFeeTo.Hex()}
	if err := client.CallContext(context.Background(), &out, "eth_call", call, "latest", nil, over); err == nil {
		t.Error("an override with both names was accepted")
	}

	// a private transaction is refused with the code of invalid params
	private := json.RawMessage(`{"blockStateCalls":[{"calls":[{"from":"0xaa00000000000000000000000000000000000001","to":"0xcc00000000000000000000000000000000000001","privateFor":["abc"]}]}]}`)
	err := client.CallContext(context.Background(), &res, "eth_simulateV1", private, "latest")
	rpcErr, ok := err.(rpc.Error)
	if !ok || rpcErr.ErrorCode() != errCodeInvalidParams || !strings.Contains(err.Error(), "public transactions only") {
		t.Errorf("private call: error %v", err)
	}

	// the beacon root and the withdrawals are overrides of a simulated block only
	for _, name := range []string{"beaconRoot", "withdrawals"} {
		over := map[string]interface{}{name: "0x0000000000000000000000000000000000000000000000000000000000000001"}
		if name == "withdrawals" {
			over = map[string]interface{}{name: []interface{}{}}
		}
		err := client.CallContext(context.Background(), &out, "eth_call", call, "latest", nil, over)
		if err == nil || !strings.Contains(err.Error(), "block override \""+name+"\" is not supported for this RPC method") {
			t.Errorf("eth_call with the override %s: error %v", name, err)
		} else if rpcErr, ok := err.(rpc.Error); !ok || rpcErr.ErrorCode() != errCodeInvalidParams {
			t.Errorf("eth_call with the override %s: want error code %d, have %v", name, errCodeInvalidParams, err)
		}
	}
}
