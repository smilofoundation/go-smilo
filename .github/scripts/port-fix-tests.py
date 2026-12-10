import re,subprocess,sys
IGN=re.compile(r"copylocks|copies lock|passes lock|struct field tag|unreachable|possible misuse|self-assignment")
def vet(pk):
    r=subprocess.run(['go','vet']+pk,capture_output=True,text=True)
    return r.stdout+r.stderr
pk=sys.argv[1:]
for it in range(40):
    out=vet(pk)
    lines=out.split('\n')
    changed=False
    for i,l in enumerate(lines):
        m=re.match(r'(?:vet: )?(\S+\.go):(\d+):(\d+): (.*)',l)
        if not m or IGN.search(l): continue
        f,ln,col,msg=m.group(1),int(m.group(2)),int(m.group(3)),m.group(4)
        if 'not enough arguments in call to' in msg and msg.rstrip().endswith('Commit') and 'have (bool)' in (lines[i+1] if i+1<len(lines) else ''):
            L=open(f).read().split('\n'); 
            if 'Commit(' in L[ln-1] and 'Commit(0,' not in L[ln-1]:
                L[ln-1]=L[ln-1].replace('Commit(','Commit(0, ',1); open(f,'w').write('\n'.join(L)); print('commit',f,ln); changed=True; break
        if 'ContractCode' in msg and 'common.Hash{}' in msg:
            L=open(f).read().split('\n'); L[ln-1]=L[ln-1].replace('common.Hash{}','common.Address{}',1); open(f,'w').write('\n'.join(L)); print('addr',f,ln); changed=True; break
        mm=re.search(r'not enough arguments in call to \S*\.(AddBalance|SubBalance|SetBalance)$',msg)
        if mm:
            name=mm.group(1)
            L=open(f).read().split('\n'); ln0=L[ln-1]
            k=ln0.find('.'+name+'(')
            if k>=0:
                j=k+len(name)+2; depth=1
                while j<len(ln0) and depth>0:
                    if ln0[j]=='(': depth+=1
                    elif ln0[j]==')': depth-=1
                    j+=1
                L[ln-1]=ln0[:j-1]+', big.NewInt(0)'+ln0[j-1:]
                open(f,'w').write('\n'.join(L)); print('bal',f,ln); changed=True; break
        if 'does not implement' in msg and 'TrieHasher' in msg:
            pass
    if not changed:
        print('\n'.join(l for l in lines if not IGN.search(l))[:4000]); break
