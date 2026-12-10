import re,subprocess,sys
M={'rawdb':'go-smilo/src/blockchain/smilobft/core/rawdb','ethdb':'go-smilo/src/blockchain/smilobft/ethdb','types':'go-smilo/src/blockchain/smilobft/core/types','leveldb':'go-smilo/src/blockchain/smilobft/ethdb/leveldb','memorydb':'go-smilo/src/blockchain/smilobft/ethdb/memorydb','trienode':'go-smilo/src/blockchain/smilobft/trie/trienode','triestate':'go-smilo/src/blockchain/smilobft/trie/triestate','common':'github.com/ethereum/go-ethereum/common','crypto':'github.com/ethereum/go-ethereum/crypto','rlp':'github.com/ethereum/go-ethereum/rlp','log':'github.com/ethereum/go-ethereum/log','metrics':'github.com/ethereum/go-ethereum/metrics','params':'go-smilo/src/blockchain/smilobft/params','hashdb':'go-smilo/src/blockchain/smilobft/trie/triedb/hashdb','pathdb':'go-smilo/src/blockchain/smilobft/trie/triedb/pathdb','state':'go-smilo/src/blockchain/smilobft/core/state','snapshot':'go-smilo/src/blockchain/smilobft/core/state/snapshot','trie':'go-smilo/src/blockchain/smilobft/trie','testutil':'go-smilo/src/blockchain/smilobft/trie/testutil','vm':'go-smilo/src/blockchain/smilobft/core/vm'}
pkgs=sys.argv[1:]
for _ in range(60):
    r=subprocess.run(['go','vet']+pkgs,capture_output=True,text=True)
    out=r.stdout+r.stderr
    m=re.search(r'(\S+\.go):(\d+):\d+: undefined: (\w+)\s',out+' ')
    if m and m.group(3) in M:
        f,name=m.group(1),m.group(3)
        s=open(f).read()
        s=re.sub(r'import \(\n','import (\n\t"%s"\n'%M[name],s,1)
        open(f,'w').write(s); print('add',name,'to',f); continue
    m=re.search(r'(\S+\.go):(\d+):\d+: "([^"]+)" imported and not used',out)
    if m:
        f,l=m.group(1),int(m.group(2)); L=open(f).read().split('\n'); del L[l-1]; open(f,'w').write('\n'.join(L)); print('del',f,l); continue
    m=re.search(r'(\S+\.go):(\d+):\d+: (\w+) redeclared in this block',out)
    if m:
        f,l=m.group(1),int(m.group(2)); L=open(f).read().split('\n')
        if 'go-smilo' in L[l-1] or 'go-ethereum' in L[l-1]:
            del L[l-1]; open(f,'w').write('\n'.join(L)); print('dedup',f,l); continue
    print(out[:3000]); break
