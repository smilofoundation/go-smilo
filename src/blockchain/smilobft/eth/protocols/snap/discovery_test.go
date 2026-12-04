package snap

import "testing"

// go-smilo sets up no DNS discovery without a list of trees, and gives the protocols a nil
// iterator. go-ethereum 1.10.3 filters it for the nodes which serve `snap`, and the dialer
// panicked on the filter of nil (every test of cmd/geth which starts a node failed with it).
func TestMakeProtocolsWithoutDiscovery(t *testing.T) {
	for _, protocol := range MakeProtocols(nil, nil) {
		if protocol.DialCandidates != nil {
			t.Errorf("%s/%d has dial candidates without a discovery source", protocol.Name, protocol.Version)
		}
	}
}
