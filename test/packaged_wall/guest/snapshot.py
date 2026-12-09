from pathlib import Path
import json,os,sys
def snapshot(pid):
    p=Path('/proc')/str(pid)
    values=dict((i.split(':',1)[0], i.split(':',1)[1].strip()) for i in (p/'status').read_text().splitlines() if ':' in i)
    def link(k): return os.readlink(p/k)
    return dict(pid=pid,exe=link('exe'),nnp=int(values['NoNewPrivs']),uid=list(map(int,values['Uid'].split())),label=(p/'attr/current').read_text().strip(),
                userns=link('ns/user'),mntns=link('ns/mnt'),cgroup=(p/'cgroup').read_text().strip())
if __name__=='__main__':print(json.dumps(snapshot(int(sys.argv[1])),sort_keys=True))
