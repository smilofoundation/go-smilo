package downloader

// The downloader of the light client keeps the message codes and the lowest protocol version of
// eth/66, which the eth protocol dropped in go-ethereum 1.13.3: its peers are the light protocol's.
const (
	// ETH66 is the lowest version of the protocol the downloader syncs with.
	ETH66 = 66
	// NodeDataMsg is the message code of the state trie nodes, the key of the throughput tracker.
	NodeDataMsg = 0x0e
)
