package core

import (
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"

	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/interfaces"
)

// The state of an engine which is not running is asked for with a request nothing answers: the call returns an
// empty state after a timeout (it blocked forever, and the RPC call with it).
func TestCoreStateWhenStopped(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	backendMock := interfaces.NewMockBackend(ctrl)
	posted := make(chan struct{})
	// nothing subscribes to the request, as when the engine is stopped
	backendMock.EXPECT().Post(gomock.Any()).Do(func(interface{}) { close(posted) })
	c := &Core{backend: backendMock}

	done := make(chan interfaces.CoreState)
	go func() { done <- c.CoreState() }()

	select {
	case state := <-done:
		assert.Nil(t, state.Height)
	case <-time.After(2 * coreStateTimeout):
		t.Fatal("CoreState did not return")
	}
	<-posted
}
