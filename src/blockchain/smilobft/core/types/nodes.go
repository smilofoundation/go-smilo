package types

import (
	"fmt"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/log"

	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

type Nodes struct {
	List    []*enode.Node
	StrList []string
}

const (
	maxParseTries     = 300
	delayBetweenTries = time.Second
	defaultTTL        = 120
)

// NewNodes parses the enodes (the endpoint of the eth protocol). With EnableNodePermissionFlag a name which
// does not resolve yet is tried again for a while.
func NewNodes(strList []string, EnableNodePermissionFlag bool) *Nodes {
	getEnode := getParseFunc(EnableNodePermissionFlag)
	return newNodes(strList, EnableNodePermissionFlag, func(enodeStr string) (*enode.Node, error) {
		return cache.Get(enodeStr, getEnode)
	})
}

// NewACNNodes parses the enodes with the endpoint of the Autonity Consensus Network: the `acn` query of the
// url, or the host of the enode with the default port of the consensus network. A node which does not parse
// is left out.
func NewACNNodes(strList []string) *Nodes {
	return newNodes(strList, true, enode.ParseACNV4)
}

func newNodes(strList []string, EnableNodePermissionFlag bool, parser func(string) (*enode.Node, error)) *Nodes {
	wg := sync.WaitGroup{}
	errCh := make(chan error, len(strList))

	n := &Nodes{
		make([]*enode.Node, len(strList)),
		make([]string, len(strList)),
	}

	for i, enodeStr := range strList {
		idx := i
		wg.Add(1)

		go func(enodeStr string) {
			log.Debug("performing", "node", enodeStr)
			newEnode, err := parser(enodeStr)
			if err != nil {
				errCh <- err
			}

			n.List[idx] = newEnode
			n.StrList[idx] = enodeStr

			wg.Done()
		}(enodeStr)
	}

	wg.Wait()
	close(errCh)

	var errs []error
	for err := range errCh {
		errs = append(errs, err)
	}

	if len(errs) != 0 {
		var msg string
		for _, err := range errs {
			if err != nil {
				msg += fmt.Sprintf("%v\n", err)
			}
		}
		log.Error("enodes parse errors", "errs", msg)
	}

	return filterNodes(n, EnableNodePermissionFlag)
}

func filterNodes(n *Nodes, EnableNodePermissionFlag bool) *Nodes {
	filtered := &Nodes{
		make([]*enode.Node, 0, len(n.List)),
		make([]string, 0, len(n.StrList)),
	}

	for i, node := range n.List {
		if node != nil {
			filtered.List = append(filtered.List, node)
			filtered.StrList = append(filtered.StrList, n.StrList[i])
		} else if !EnableNodePermissionFlag {
			// we want to store raw enodes for later checks
			filtered.StrList = append(filtered.StrList, n.StrList[i])
		}
	}

	return filtered
}

func getParseFunc(EnableNodePermissionFlag bool) func(string) (*enode.Node, error) {
	getEnode := enode.ParseV4WithResolve
	if EnableNodePermissionFlag {
		getEnode = enode.GetParseV4WithResolveMaxTry(maxParseTries, delayBetweenTries)
	}
	return getEnode
}

var cache = &domainCache{m: make(map[string]resolvedNode)}

type domainCache struct {
	m map[string]resolvedNode
	sync.RWMutex
}

type resolvedNode struct {
	node  *enode.Node
	count int
}

func (c *domainCache) Get(enodeStr string, getter func(string) (*enode.Node, error)) (*enode.Node, error) {
	c.RLock()
	node, ok := c.m[enodeStr]
	c.RUnlock()

	if !ok {
		// could be slow, so mutex is used
		n, err := getter(enodeStr)
		if err != nil {
			return nil, err
		}
		c.Lock()
		node = resolvedNode{node: n}
		c.m[enodeStr] = node
		c.Unlock()
	}

	c.Lock()
	node.count++
	if node.count >= defaultTTL {
		// reset the cache if TTL is reached
		delete(c.m, enodeStr)
	}
	c.Unlock()
	return node.node, nil
}
