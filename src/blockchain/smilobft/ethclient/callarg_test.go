package ethclient

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	smilobft "go-smilo/src/blockchain/smilobft"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// The authorization list of a call (EIP-7702) is sent to the node, and left out when there is none.
func TestToCallArgAuthorizationList(t *testing.T) {
	msg := smilobft.CallMsg{To: &common.Address{1}}
	if _, ok := toCallArg(msg).(map[string]interface{})["authorizationList"]; ok {
		t.Fatal("a call without an authorization list sends one")
	}
	msg.AuthorizationList = []types.SetCodeAuthorization{{ChainID: *uint256.NewInt(1), Address: common.Address{2}, Nonce: 3}}
	list, ok := toCallArg(msg).(map[string]interface{})["authorizationList"].([]types.SetCodeAuthorization)
	if !ok || len(list) != 1 || list[0].Nonce != 3 {
		t.Fatalf("authorization list not sent: %v", list)
	}
}
