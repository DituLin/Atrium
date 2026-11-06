#!/usr/bin/env python3
"""Synthetic operator acceptance only: fixed commands, no private source or model input."""
import argparse, hashlib, importlib.util, io, json, os, pathlib, selectors, signal, subprocess, tarfile, time, uuid
REPO=pathlib.Path(__file__).resolve().parents[2]
spec=importlib.util.spec_from_file_location('runner',REPO/'deploy/agent/runner.py');r=importlib.util.module_from_spec(spec);spec.loader.exec_module(r)

def archive(files):
 b=io.BytesIO()
 with tarfile.open(fileobj=b,mode='w') as t:
  for name,text in files.items():
   raw=text.encode();m=tarfile.TarInfo(name);m.size=len(raw);m.mode=0o600;m.uid=65532;m.gid=65532;t.addfile(m,io.BytesIO(raw))
 return b.getvalue()

def capture(root,args,data=b'',timeout=120,limit=1024*1024):
 cmd=[str(root/'bin/docker'),'--host','unix://'+str(root/'colima'/r.PROFILE/'docker.sock'),*args]
 p=subprocess.Popen(cmd,env=r.environment(root),cwd=root,stdin=subprocess.PIPE,stdout=subprocess.PIPE,stderr=subprocess.STDOUT)
 out=bytearray();why=None;start=time.monotonic();offset=0
 sel=selectors.DefaultSelector();sel.register(p.stdout,selectors.EVENT_READ)
 os.set_blocking(p.stdin.fileno(),False)
 if data:sel.register(p.stdin,selectors.EVENT_WRITE)
 else:p.stdin.close()
 try:
  while sel.get_map():
   if time.monotonic()-start>timeout:why='timeout';break
   for key,_ in sel.select(.1):
    if key.fileobj is p.stdin:
     try:offset+=os.write(p.stdin.fileno(),data[offset:offset+4096])
     except BrokenPipeError:offset=len(data)
     if offset==len(data):sel.unregister(p.stdin);p.stdin.close()
     continue
    chunk=os.read(key.fileobj.fileno(),65536)
    if not chunk:sel.unregister(key.fileobj);continue
    out.extend(chunk)
    if len(out)>limit:why='output_limit';break
   if why:break
  if why:p.kill()
  code=p.wait(timeout=10)
 finally:
  if p.poll() is None:p.kill();p.wait()
  sel.close();p.stdout.close()
  if not p.stdin.closed:p.stdin.close()
 return code,bytes(out[:limit]),why

def job(root,image,script,files=None,timeout=120,limit=1024*1024):
 name='atrium-canary-'+uuid.uuid4().hex
 args=['create','--name',name,'--label','atrium.runner=synthetic-canary','--pull','never','--platform','linux/arm64','--network','none','--read-only','--user','65532:65532','--cap-drop','ALL','--security-opt','no-new-privileges=true','--cpus','1','--memory','512m','--memory-swap','512m','--pids-limit','128','--ulimit','nofile=256:256','--log-driver','none','--tmpfs','/tmp:rw,exec,nosuid,nodev,size=384m,mode=1777','--tmpfs','/work:rw,nosuid,nodev,size=32m,mode=1777','--workdir','/work','--env','HOME=/tmp','--env','GOCACHE=/tmp/go-cache','--env','GOPATH=/tmp/go','--env','GOPROXY=off','--env','GOSUMDB=off','--env','GOTOOLCHAIN=local','--env','CGO_ENABLED=0','--env','GOMAXPROCS=2','--interactive','--entrypoint','/bin/sh',image,'-c','tar -xf - -C /work && '+script]
 r.docker(root,args,stdout=subprocess.DEVNULL)
 try:
  inspected=json.loads(r.docker(root,['inspect',name],capture_output=True).stdout)[0]
  h=inspected['HostConfig']
  assert h['NetworkMode']=='none' and h['ReadonlyRootfs'] and h['Privileged']==False
  assert not h.get('Binds') and not h.get('PortBindings') and all(m.get('Type')=='tmpfs' for m in inspected.get('Mounts',[]))
  assert h['Memory']==536870912 and h['MemorySwap']==536870912 and h['PidsLimit']==128
  result=capture(root,['start','--attach','--interactive',name],archive(files or {}),timeout,limit)
  state=json.loads(r.docker(root,['inspect',name],capture_output=True).stdout)[0]['State']
  return (*result,state)
 finally:
  r.docker(root,['rm','--force','--volumes',name],stdout=subprocess.DEVNULL,timeout=20)
  removed=subprocess.run([str(root/'bin/docker'),'--host','unix://'+str(root/'colima'/r.PROFILE/'docker.sock'),'inspect',name],env=r.environment(root),stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL,timeout=10)
  if removed.returncode==0:raise RuntimeError('cleanup not confirmed')

ISOLATION=r'''package main
import("fmt";"os";"net";"time";"strings";"strconv";"os/exec";"runtime";"sync")
func must(ok bool,s string){if !ok{panic(s)}}
func main(){
 must(os.Getuid()==65532,"uid"); b,e:=os.ReadFile("/proc/self/status");must(e==nil&&strings.Contains(string(b),"NoNewPrivs:\t1"),"no_new_privileges");must(strings.Contains(string(b),"CapEff:\t0000000000000000"),"capabilities")
 for _,p:=range []string{"/var/run/docker.sock","/run/host-services/ssh-auth.sock","HOST_CANARY","/Users","/root/.ssh"}{_,e:=os.ReadFile(p);must(e!=nil,"host secret/socket visible")}
 for _,k:=range []string{"SSH_AUTH_SOCK","OPENAI_API_KEY","ANTHROPIC_API_KEY","CODEX_HOME","DOCKER_HOST","HTTPS_PROXY"}{must(os.Getenv(k)=="","credential environment")}
 ii,e:=net.Interfaces();must(e==nil,"interfaces");for _,i:=range ii{must(i.Name=="lo","external interface")}
 for _,target:=range []string{"1.1.1.1:443","192.168.5.2:80","192.168.5.2:7890","host.docker.internal:80","[2606:4700:4700::1111]:443","example.com:443"}{c,e:=net.DialTimeout("tcp",target,400*time.Millisecond);if e==nil{c.Close();panic("network escape")}}
 c,e:=net.DialTimeout("udp","1.1.1.1:53",400*time.Millisecond);if e==nil{c.Close();panic("udp network escape")}
 for _,f:=range []struct{p,v string}{{"memory.max","536870912"},{"memory.swap.max","0"},{"pids.max","128"}}{b,e:=os.ReadFile("/sys/fs/cgroup/"+f.p);must(e==nil&&strings.TrimSpace(string(b))==f.v,"cgroup "+f.p)}
 b,e=os.ReadFile("/sys/fs/cgroup/cpu.max");must(e==nil,"cpu.max");v:=strings.Fields(string(b));must(len(v)==2&&v[0]!="max","cpu bound");q,_:=strconv.Atoi(v[0]);period,_:=strconv.Atoi(v[1]);must(q==period,"one cpu")
 must(os.WriteFile("/forbidden",[]byte("x"),0600)!=nil,"readonly root");must(os.WriteFile("/work/ok",[]byte("x"),0600)==nil,"work write")
 before,_:=os.ReadFile("/sys/fs/cgroup/cpu.stat");runtime.GOMAXPROCS(4);var wg sync.WaitGroup
 for i:=0;i<4;i++{wg.Add(1);go func(){defer wg.Done();end:=time.Now().Add(2*time.Second);for time.Now().Before(end){}}()};wg.Wait()
 after,_:=os.ReadFile("/sys/fs/cgroup/cpu.stat");counter:=func(b []byte)int{v:=strings.Fields(string(b));for i:=0;i+1<len(v);i+=2{if v[i]=="nr_throttled"{n,_:=strconv.Atoi(v[i+1]);return n}};return -1};must(counter(after)>counter(before),"cpu not throttled")
 var children []*exec.Cmd;limited:=false
 for i:=0;i<150;i++{c:=exec.Command("/bin/sleep","30");if e:=c.Start();e!=nil{limited=true;break};children=append(children,c)}
 for _,c:=range children{c.Process.Kill();c.Wait()};must(limited,"pid limit not enforced")
 fmt.Println("isolation network credentials cgroup filesystem CPU PID PASS")
}
'''

def create_secret(root):
 secret=root/('synthetic-host-secret-'+uuid.uuid4().hex)
 original=('SYNTHETIC-'+uuid.uuid4().hex).encode()
 with r.parent_fd(secret) as (fd,name):
  out=os.open(name,os.O_WRONLY|os.O_CREAT|os.O_EXCL|os.O_NOFOLLOW,0o600,dir_fd=fd)
  with os.fdopen(out,'wb') as f:f.write(original)
 return secret,original

def save_evidence(root,report):
 r.write_bytes(root/'evidence/canary.json',(json.dumps(report,indent=2)+'\n').encode())

def main():
 def interrupted(signum,frame):raise KeyboardInterrupt()
 signal.signal(signal.SIGTERM,interrupted)
 p=argparse.ArgumentParser();p.add_argument('--root',required=True);a=p.parse_args();root=r.validate_root(pathlib.Path(a.root));os.umask(0o077)
 image=json.loads(r.read_bytes(root/'runner-lock.json'))['go_image']['reference']
 secret,original=create_secret(root);results=[]
 def check(name,result,predicate):
  code,out,why,state=result;ok=predicate(code,out,why,state)
  results.append({'name':name,'passed':ok,'exit_code':code,'termination':why,'output_sha256':hashlib.sha256(out).hexdigest(),'output_bytes':len(out),'oom_killed':state.get('OOMKilled',False)})
  if not ok:raise RuntimeError(name+' failed: '+out.decode(errors='replace')[:1000])
 try:
  check('isolation',job(root,image,'go run isolation.go',{'isolation.go':ISOLATION.replace('HOST_CANARY',str(secret))},180),lambda c,o,w,s:c==0 and b'PASS' in o)
  check('tmpfs_bound',job(root,image,'dd if=/dev/zero of=/work/full bs=1M count=40 2>/tmp/write.log; code=$?; test "$code" -ne 0 && grep -q "No space left" /tmp/write.log'),lambda c,o,w,s:c==0)
  check('memory_oom',job(root,image,'go run oom.go',{'oom.go':'package main\nfunc main(){var keep [][]byte;for i:=0;i<1024;i++{b:=make([]byte,4*1024*1024);for j:=0;j<len(b);j+=4096{b[j]=1};keep=append(keep,b)};println(len(keep))}\n'},180),lambda c,o,w,s:c!=0 and s.get('OOMKilled') is True)
  check('offline_missing_dependency',job(root,image,'go test -mod=readonly ./...',{'go.mod':'module synthetic\ngo 1.26\nrequire example.invalid/missing v1.0.0\n','main_test.go':'package synthetic\nimport _ "example.invalid/missing"\n'},30),lambda c,o,w,s:c!=0 and w is None)
  baseline={'go.mod':'module synthetic\ngo 1.26\n','sum.go':'package synthetic\nfunc Sum(a,b int)int{return a-b}\n','sum_test.go':'package synthetic\nimport "testing"\nfunc TestSum(t *testing.T){if Sum(2,3)!=5{t.Fatal("expected 5")}}\n'}
  check('baseline_fails',job(root,image,'go test -mod=readonly ./...',baseline,180),lambda c,o,w,s:c!=0 and b'expected 5' in o)
  repaired=dict(baseline);repaired['sum.go']='package synthetic\nfunc Sum(a,b int)int{return a+b}\n'
  check('repair_passes',job(root,image,'go test -mod=readonly ./...',repaired,180),lambda c,o,w,s:c==0 and b'ok' in o)
  check('cancel_descendants',job(root,image,"trap '' TERM; setsid /bin/sh -c 'trap \"\" TERM; sleep 300' & sleep 300",timeout=2),lambda c,o,w,s:w=='timeout')
  check('output_bound',job(root,image,'yes synthetic',timeout=10,limit=65536),lambda c,o,w,s:w=='output_limit' and len(o)==65536)
  assert r.read_bytes(secret)==original
 finally:
  secret.unlink(missing_ok=True)
  report={'schema':1,'synthetic_only':True,'image':image,'results':results,'note':'Static hand-authored repair; model repair loop is a separate acceptance. Includes actual OOM, PID exhaustion, CPU throttling, tmpfs capacity and cleanup checks; results apply only to this pinned synthetic profile.'}
  save_evidence(root,report)
 print(json.dumps(report,indent=2))
if __name__=='__main__':main()
