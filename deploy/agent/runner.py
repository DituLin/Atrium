#!/usr/bin/env python3
"""Trusted operator bootstrap only. Never accepts or executes model commands."""
import argparse, contextlib, hashlib, json, os, pathlib, platform, shutil, stat, subprocess, tarfile, tempfile, urllib.request, uuid
HERE = pathlib.Path(__file__).resolve().parent
PROFILE = 'atrium-runner'
DNS_REPAIR = """import os,pathlib
p=pathlib.Path('/etc/resolv.conf')
if not p.exists():
 t=pathlib.Path('/etc/resolv.conf.atrium-tmp')
 with open(t,'x') as f:f.write('nameserver 1.1.1.1\\noptions timeout:2 attempts:2\\n')
 os.chmod(t,0o644);os.replace(t,p)
print('resolver_file_present',p.is_file())
"""
MARKER = '.atrium-runner-v1'

def regular(path):
    p = pathlib.Path(path)
    for part in [p, *p.parents]:
        try: info=part.lstat()
        except FileNotFoundError: continue
        if stat.S_ISLNK(info.st_mode): raise ValueError('symlink path rejected')
        if part != p and not stat.S_ISDIR(info.st_mode): raise ValueError('non-directory parent')
        if part == p and not (stat.S_ISDIR(info.st_mode) or stat.S_ISREG(info.st_mode)):
            raise ValueError('special file rejected')
    return p

@contextlib.contextmanager
def parent_fd(path):
    p=pathlib.Path(path)
    if not p.is_absolute() or '..' in p.parts: raise ValueError('absolute path required')
    fd=os.open('/',os.O_RDONLY|os.O_DIRECTORY)
    try:
        for component in p.parts[1:-1]:
            child=os.open(component,os.O_RDONLY|os.O_DIRECTORY|os.O_NOFOLLOW,dir_fd=fd)
            os.close(fd);fd=child
        yield fd,p.name
    finally: os.close(fd)

def file_leaf(fd,name):
    try: info=os.stat(name,dir_fd=fd,follow_symlinks=False)
    except FileNotFoundError: return
    if not stat.S_ISREG(info.st_mode): raise ValueError('regular file required')

@contextlib.contextmanager
def atomic_output(path,mode=0o600):
    # Pinned parent descriptors prevent symlink parents; rename never follows a leaf.
    with parent_fd(path) as (fd,name):
        file_leaf(fd,name)
        temporary='.'+name+'.'+uuid.uuid4().hex+'.tmp'
        created=False
        try:
            out=os.open(temporary,os.O_WRONLY|os.O_CREAT|os.O_EXCL|os.O_NOFOLLOW,mode,dir_fd=fd);created=True
            with os.fdopen(out,'wb') as f:
                os.fchmod(f.fileno(),mode);yield f;f.flush();os.fsync(f.fileno())
            file_leaf(fd,name)
            os.replace(temporary,name,src_dir_fd=fd,dst_dir_fd=fd);created=False
        finally:
            if created: os.unlink(temporary,dir_fd=fd)

def write_bytes(path,data,mode=0o600):
    with atomic_output(path,mode) as f:f.write(data)

def read_bytes(path):
    with parent_fd(path) as (fd,name):
        file_leaf(fd,name)
        opened=os.open(name,os.O_RDONLY|os.O_NOFOLLOW|os.O_NONBLOCK,dir_fd=fd)
        with os.fdopen(opened,'rb') as f:
            if not stat.S_ISREG(os.fstat(f.fileno()).st_mode):raise ValueError('regular file required')
            return f.read()

def validate_root(root,lock=None):
    root=regular(root)
    if not root.is_absolute() or root==pathlib.Path('/'):raise ValueError('absolute dedicated root required')
    info=root.stat()
    if not stat.S_ISDIR(info.st_mode) or info.st_uid!=os.getuid() or stat.S_IMODE(info.st_mode)!=0o700:
        raise ValueError('runner root must be owned mode0700')
    read_bytes(root/MARKER)
    expected=lock if lock is not None else json.loads(read_bytes(HERE/'runner-lock.json'))
    if json.loads(read_bytes(root/'runner-lock.json'))!=expected:raise ValueError('installed lock mismatch')
    verify(root)
    return root

def environment(root):
    return {'PATH': str(root/'bin')+':/usr/bin:/bin:/usr/sbin:/sbin', 'HOME':str(root/'home'),
            'COLIMA_HOME':str(root/'colima'),'COLIMA_CACHE_HOME':str(root/'cache/colima'),
            'LIMA_HOME':str(root/'lima'),'DOCKER_CONFIG':str(root/'docker'),
            'XDG_CONFIG_HOME':str(root/'config'),'XDG_CACHE_HOME':str(root/'cache'),
            'TMPDIR':str(root/'tmp'),'LANG':'en_US.UTF-8','USER':__import__('pwd').getpwuid(os.getuid()).pw_name}

def digest(path):
    with parent_fd(path) as (fd,name):
        file_leaf(fd,name)
        opened=os.open(name,os.O_RDONLY|os.O_NOFOLLOW|os.O_NONBLOCK,dir_fd=fd)
        with os.fdopen(opened,'rb') as f:
            if not stat.S_ISREG(os.fstat(f.fileno()).st_mode):raise ValueError('regular file required')
            return hashlib.file_digest(f,'sha256').hexdigest()

def download(item, target):
    if target.exists():
        if digest(regular(target)) != item['sha256']: raise ValueError('cached archive checksum mismatch')
        return
    with urllib.request.urlopen(item['url'],timeout=60) as src, atomic_output(target) as dst:
        total=0;h=hashlib.sha256()
        while chunk:=src.read(1024*1024):
            total+=len(chunk)
            if total>256*1024*1024: raise ValueError('archive limit')
            dst.write(chunk);h.update(chunk)
        if h.hexdigest()!=item['sha256']: raise ValueError('download checksum mismatch')

def extract(archive, destination):
    with tarfile.open(archive,'r:gz') as t:
        members=[m for m in t.getmembers() if not (m.name=='./share/doc/lima/templates' and m.issym() and m.linkname=='../../lima/templates')]
        if len(members)>20000 or sum(m.size for m in members)>512*1024*1024: raise ValueError('archive bounds')
        for m in members:
            p=pathlib.PurePosixPath(m.name)
            if p.is_absolute() or '..' in p.parts or not (m.isfile() or m.isdir()):
                raise ValueError('nonregular or escaping archive entry')
        t.extractall(destination,members=members,filter='data')

def call(root, args, **kw):
    return subprocess.run(args,env=environment(root),cwd=root,check=True,timeout=kw.pop('timeout',900),**kw)

def docker(root,args,**kw):
    return call(root,[str(root/'bin/docker'),'--host','unix://'+str(root/'colima'/PROFILE/'docker.sock'),*args],**kw)

def copy_tree(source,destination):
    destination=regular(destination)
    destination.mkdir(mode=0o700,exist_ok=True)
    for child in source.iterdir():
        if child.is_symlink():raise ValueError('symlink source')
        target=destination/child.name
        if child.is_dir():copy_tree(child,target)
        elif child.is_file():
            with atomic_output(target,stat.S_IMODE(child.stat().st_mode)&0o755) as out,open(child,'rb') as src:
                shutil.copyfileobj(src,out)
        else:raise ValueError('special source')

def install(root, lock):
    root=regular(root)
    if root.exists():
        if not regular(root/MARKER).is_file(): raise ValueError('existing unowned root rejected')
    else: root.mkdir(mode=0o700)
    if root.stat().st_uid!=os.getuid() or stat.S_IMODE(root.stat().st_mode)!=0o700: raise ValueError('root must be owned mode0700')
    write_bytes(root/MARKER,b'')
    for d in ['bin','downloads','home','colima','lima','docker','config','cache','tmp','evidence']:
        regular(root/d).mkdir(mode=0o700,exist_ok=True)
    for name in ['colima','lima','docker']:
        item=lock[name]; archive=root/'downloads'/pathlib.PurePosixPath(item['url']).name
        download(item,archive)
        if name=='colima':
            target=regular(root/'bin/colima'); write_bytes(target,read_bytes(archive),0o700)
        else:
            with tempfile.TemporaryDirectory(dir=root/'tmp') as stage:
                extract(archive,stage)
                if name=='lima':
                    for child in pathlib.Path(stage).iterdir():
                        dest=regular(root/child.name)
                        if child.is_dir():
                            copy_tree(child,dest)
                        else: write_bytes(dest,read_bytes(child),stat.S_IMODE(child.stat().st_mode)&0o755)
                else:
                    target=regular(root/'bin/docker');write_bytes(target,read_bytes(pathlib.Path(stage)/'docker/docker'),0o700)
    configdir=regular(root/'colima'/PROFILE);configdir.mkdir(mode=0o700,exist_ok=True)
    config=regular(configdir/'colima.yaml')
    if config.exists() and read_bytes(config)!=read_bytes(HERE/'runner-colima.yaml'):
        raise ValueError('existing VM config differs; inspect manually, never overwrite')
    write_bytes(config,read_bytes(HERE/'runner-colima.yaml'))
    write_bytes(root/'runner-lock.json',(json.dumps(lock,indent=2)+'\n').encode())
    write_bytes(root/'docker/config.json',b'{}\n')
    attest(root)
    for cmd in [['colima','version'],['limactl','--version'],['docker','--version']]:call(root,[str(root/'bin'/cmd[0]),*cmd[1:]],timeout=30)

def attest(root):
    paths=[p for folder in ['bin','share'] for p in (root/folder).rglob('*') if p.is_file()]
    paths += [root/'colima'/PROFILE/'colima.yaml',root/'docker/config.json']
    record={str(p.relative_to(root)):digest(regular(p)) for p in sorted(paths)}
    write_bytes(root/'installed-files.json',(json.dumps(record,sort_keys=True,indent=2)+'\n').encode())

def verify(root):
    record=json.loads(read_bytes(root/'installed-files.json'))
    if not all(k in record for k in ['bin/colima','bin/limactl','bin/docker','colima/'+PROFILE+'/colima.yaml','docker/config.json']):
        raise ValueError('incomplete installation manifest')
    for name,expected in record.items():
        p=pathlib.PurePosixPath(name)
        if p.is_absolute() or '..' in p.parts:raise ValueError('invalid installation manifest')
        if digest(regular(root/name))!=expected:raise ValueError('installed file changed: '+name)
    return record

def main():
    p=argparse.ArgumentParser();p.add_argument('action',choices=['install','start','pull','inspect','stop']);p.add_argument('--root',required=True)
    a=p.parse_args();root=regular(pathlib.Path(a.root))
    if not root.is_absolute() or root==pathlib.Path('/'):raise ValueError('absolute dedicated root required')
    if platform.system()!='Darwin' or platform.machine()!='arm64':raise ValueError('requires Darwin arm64')
    os.umask(0o077)
    lock=json.loads((HERE/'runner-lock.json').read_text())
    if a.action=='install':install(root,lock);return
    validate_root(root,lock)
    if a.action=='start':
        call(root,[str(root/'bin/colima'),'start','--profile',PROFILE,'--vm-type','vz','--arch','aarch64','--runtime','docker','--cpus','2','--memory','4','--root-disk','4','--disk','8','--mount','none','--mount-type','virtiofs','--activate=false','--network-address=false','--port-forwarder','none','--dns','1.1.1.1','--ssh-config=false','--ssh-agent=false','--vz-rosetta=false','--binfmt=false','--kubernetes=false','--env','http_proxy=,https_proxy=,ftp_proxy=,no_proxy=,HTTP_PROXY=,HTTPS_PROXY=,FTP_PROXY=,NO_PROXY='])
        call(root,[str(root/'bin/colima'),'ssh','--profile',PROFILE,'--','sudo','python3','-c',DNS_REPAIR],timeout=30)
        attest(root)
    elif a.action=='pull':docker(root,['pull','--platform','linux/arm64',lock['go_image']['reference']])
    elif a.action=='stop':call(root,[str(root/'bin/colima'),'stop','--profile',PROFILE])
    else:
        call(root,[str(root/'bin/colima'),'status','--profile',PROFILE])
        vm=json.loads(call(root,[str(root/'bin/limactl'),'list','--json','colima-'+PROFILE],capture_output=True).stdout)
        config=vm['config'];ssh=config.get('ssh',{});forwards=config.get('portForwards',[])
        summary={k:vm.get(k) for k in ['name','status','vmType','arch','cpus','memory','disk','limaVersion']}
        summary.update({'host_mounts':len(config.get('mounts') or []),'forward_agent':ssh.get('forwardAgent',False),'load_host_ssh_keys':ssh.get('loadDotSSHPubKeys',False),'proxy_values_empty':all(not v for k,v in config.get('env',{}).items() if 'proxy' in k.lower()),'dynamic_ports_disabled':any(f.get('ignore') and f.get('proto')=='any' for f in forwards),'control_socket_count':sum(bool(f.get('guestSocket')) for f in forwards)})
        if summary['host_mounts'] or summary['forward_agent'] or summary['load_host_ssh_keys'] or not summary['dynamic_ports_disabled'] or not summary['proxy_values_empty']:raise ValueError('VM isolation configuration mismatch')
        print(json.dumps(summary))
        docker(root,['info','--format','{"server_version":"{{.ServerVersion}}","os":"{{.OSType}}","architecture":"{{.Architecture}}","cpus":{{.NCPU}},"memory_bytes":{{.MemTotal}},"cgroup_version":"{{.CgroupVersion}}"}'])
        docker(root,['image','inspect',lock['go_image']['reference'],'--format','{{json .RepoDigests}}'])
if __name__=='__main__':main()
