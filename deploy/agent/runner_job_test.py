import base64
import copy
import datetime as dt
import hashlib
import importlib.util
import io
import json
import os
from pathlib import Path
import signal
import subprocess
import sys
import tarfile
import tempfile
import time
import unittest
from unittest import mock
SPEC=importlib.util.spec_from_file_location('controller',Path(__file__).with_name('runner-job.py'))
c=importlib.util.module_from_spec(SPEC);SPEC.loader.exec_module(c)
IMAGE=json.loads((c.HERE/'runner-lock.json').read_text())['go_image']['reference'].split(':')[-1]

def request(seconds=120,jobid='atrium-01000000000000000000000000'):
 baseline=[{'path':'sum.go','content':'package synthetic\nfunc Sum(a,b int)int{return a-b}\n'},
           {'path':'sum_test.go','content':'package synthetic\n// trusted test\n'}]
 candidate=copy.deepcopy(baseline);candidate[0]['content']=candidate[0]['content'].replace('a-b','a+b')
 payload=json.dumps({'profile':c.PROFILE,'baseline':baseline,'candidate':candidate},separators=(',',':'))
 return {'schema':1,'operation':'run','job':{'job_id':jobid,'owner_id':'1'*64,'request_sha256':hashlib.sha256(payload.encode()).hexdigest(),'profile_digest':'2'*64,'image_digest':IMAGE,'deadline_at':(dt.datetime.now(dt.timezone.utc)+dt.timedelta(seconds=seconds)).isoformat().replace('+00:00','Z')},'payload_json':payload}

def rebound(req,payload):
 req=copy.deepcopy(req);req['payload_json']=json.dumps(payload,separators=(',',':'));req['job']['request_sha256']=hashlib.sha256(req['payload_json'].encode()).hexdigest();return req

class ProtocolTests(unittest.TestCase):
 def test_exact_payload_utf8_binding(self):
  req=request();files,_=c.validate_request(req,IMAGE);self.assertEqual(len(files[0]),2)
  req['payload_json']+=' '
  with self.assertRaises(c.ControllerError):c.validate_request(req,IMAGE)
 def test_duplicate_and_extra_fields_rejected(self):
  with self.assertRaises(c.ControllerError):c.decode('{"schema":1,"schema":1}')
  for extra in ['argv','root','image','command']:
   req=request();req[extra]='untrusted'
   with self.subTest(extra=extra),self.assertRaises(c.ControllerError):c.validate_request(req,IMAGE)
 def test_invalid_paths_and_tests_changes(self):
  for path in ['../secret.go','/host.go','x/../../host.go','go.mod','vendor/x.go','.hidden/x.go','x.go;echo']:
   req=request();payload=c.decode(req['payload_json']);payload['candidate'][0]['path']=path
   with self.subTest(path=path),self.assertRaises(c.ControllerError):c.validate_request(rebound(req,payload),IMAGE)
  req=request();payload=c.decode(req['payload_json']);payload['candidate'][1]['content']='changed tests'
  with self.assertRaises(c.ControllerError):c.validate_request(rebound(req,payload),IMAGE)
 def test_identity_deadline_and_limits(self):
  for key,value in [('owner_id','A'*64),('image_digest','0'*64),('job_id','../../x'),('deadline_at','invalid')]:
   req=request();req['job'][key]=value
   with self.subTest(key=key),self.assertRaises(c.ControllerError):c.validate_request(req,IMAGE)
  with self.assertRaises(c.ControllerError):c.validate_request(request(601),IMAGE)
  with self.assertRaises(c.ControllerError):c.validate_request(request(-1),IMAGE)
  req=request();payload=c.decode(req['payload_json']);payload['baseline'][0]['content']='x'*8193
  with self.assertRaises(c.ControllerError):c.validate_request(rebound(req,payload),IMAGE)
 def test_fixed_archive_and_command(self):
  files,_=c.validate_request(request(),IMAGE)
  with tarfile.open(fileobj=io.BytesIO(c.source_tar(files[0]))) as t:
   self.assertEqual(t.extractfile('go.mod').read(),c.GO_MOD)
   self.assertTrue(all(x.uid==65532 and x.mode==0o600 for x in t.getmembers()))
  args=c.create_args(request()['job'],'baseline','pinned')
  self.assertIn('--read-only',args);self.assertEqual(args[args.index('--network')+1],'none');self.assertEqual(args[-1],c.COMMAND)

class FakeDocker:
 cancel_check=None
 def __init__(self,items=None,unavailable=False):self.items=items or {};self.unavailable=unavailable;self.removed=[]
 def checked(self,args,seconds=10):
  if self.unavailable:raise c.ControllerError('docker_unavailable')
  if args[0]=='rm':self.removed.append(args[-1]);self.items={p:v for p,v in self.items.items() if v['Id']!=args[-1]}
  return b'29'
 def find(self,job,phase,seconds=10):
  if self.unavailable:raise c.ControllerError('docker_unavailable')
  return self.items.get(phase)

class StateTests(unittest.TestCase):
 def test_absent_differs_from_unreachable_and_pending_create(self):
  with tempfile.TemporaryDirectory() as d:
   root=Path(d).resolve();job=request()['job'];p=c.state_path(root,job)
   for states,unavailable,expected in [({},False,True),({},True,False),({'baseline':'create_pending'},False,False)]:
    record={'job':job,'phases':states}
    with self.subTest(states=states,unavailable=unavailable):self.assertEqual(c.cleanup(FakeDocker(unavailable=unavailable),job,record,p),expected)
 def test_matching_pending_container_can_be_removed(self):
  with tempfile.TemporaryDirectory() as d:
   root=Path(d).resolve();job=request()['job'];p=c.state_path(root,job);record={'job':job,'phases':{'baseline':'create_pending'}};docker=FakeDocker({'baseline':{'Id':'a'*64}})
   self.assertTrue(c.cleanup(docker,job,record,p));self.assertEqual(docker.removed,['a'*64])
 def test_terminal_tombstone_prevents_late_run(self):
  with tempfile.TemporaryDirectory() as d:
   root=Path(d).resolve();req=request();p=c.state_path(root,req['job']);c.persist(p,{'state':'terminal'})
   with mock.patch.object(c.subprocess,'Popen') as spawn,self.assertRaises(c.ControllerError):c.parent_run(root,req,0,b'')
   spawn.assert_not_called()
 def test_label_mismatch_never_treated_as_owned(self):
  job=request()['job'];docker=c.Docker(Path('/private/tmp'),0);item={'Id':'a'*64,'Config':{'Labels':c.labels(job,'baseline')}};item['Config']['Labels'][c.LABEL_PREFIX+'owner']='9'*64
  with mock.patch.object(docker,'checked',side_effect=[json.dumps({'ID':'a'*64,'Names':c.container_name(job,'baseline')}).encode(),json.dumps([item]).encode()]):
   with self.assertRaises(c.ControllerError):docker.find(job,'baseline')
 def test_lock_exclusion_and_cancel_identity(self):
  with tempfile.TemporaryDirectory() as d:
   root=Path(d).resolve();lock=c.acquire_lock(root)
   try:
    with self.assertRaises(c.ControllerError):c.acquire_lock(root)
    job=request()['job'];p=c.state_path(root,job);c.persist(p,{'job':job,'state':'reserved'});c.request_recovery_cancel(root,job);self.assertEqual(c.decode(c.r.read_bytes(p.with_suffix('.cancel'))),job)
    wrong=dict(job,request_sha256='8'*64)
    with self.assertRaises(c.ControllerError):c.request_recovery_cancel(root,wrong)
   finally:os.close(lock)
 def test_abandoned_atomic_state_temp_cleanup_and_cancel_temp_preserved(self):
  with tempfile.TemporaryDirectory() as d:
   root=Path(d).resolve();lock=c.acquire_lock(root)
   try:
    job=request()['job'];directory=c.state_path(root,job).parent
    state=directory/('.'+job['job_id']+'.json.'+'a'*32+'.tmp')
    cancel=directory/('.'+job['job_id']+'.cancel.'+'b'*32+'.tmp')
    state.write_bytes(b'{partial');cancel.write_bytes(b'{active')
    c.prune_records(root);self.assertFalse(state.exists());self.assertEqual(cancel.read_bytes(),b'{active')
    unknown=directory/'.unknown.tmp';unknown.write_bytes(b'x')
    with self.assertRaises(c.ControllerError):c.prune_records(root)
    unknown.unlink();state.symlink_to(cancel)
    with self.assertRaises(c.ControllerError):c.prune_records(root)
    self.assertEqual(cancel.read_bytes(),b'{active');state.unlink()
    state.write_bytes(b'x'*262145)
    with self.assertRaises(c.ControllerError):c.prune_records(root)
    self.assertTrue(state.exists())
   finally:os.close(lock)
 def test_service_start_gate_missing_pending_invalid_and_recovery_bypass(self):
  with tempfile.TemporaryDirectory() as d:
   root=Path(d).resolve();c.check_service_start(root);c.mkdir_private(root/'service')
   for value in [{'schema':1,'start_pending':False},{'schema':1,'start_pending':True},{'schema':1},{'schema':1,'start_pending':'false'}]:
    c.persist(root/'service/state.json',value)
    if value.get('start_pending') is False:c.check_service_start(root)
    else:
     with self.assertRaises(c.ControllerError):c.check_service_start(root)
   c.persist(root/'service/state.json',{'schema':1,'start_pending':True})
   req={'schema':1,'operation':'recover','job':request()['job']}
   with mock.patch.object(c,'Docker',return_value=FakeDocker()):self.assertTrue(c.recover(root,req,0)['cleanup_confirmed'])
   (root/'service/state.json').chmod(0o644)
   with self.assertRaises(c.ControllerError):c.check_service_start(root)
   (root/'service/state.json').unlink();(root/'service/state.json').symlink_to(root/'outside')
   with self.assertRaises(c.ControllerError):c.check_service_start(root)
 def test_retention_only_expired_confirmed_terminal(self):
  with tempfile.TemporaryDirectory() as d:
   root=Path(d).resolve();lock=c.acquire_lock(root)
   try:
    job=request(-10)['job'];directory=c.state_path(root,job).parent
    for i in range(258):
     j=dict(job,job_id='atrium-'+str(i).zfill(26));c.persist(directory/(j['job_id']+'.json'),{'job':j,'state':'terminal','report':{'cleanup_confirmed':True}})
    unknown=dict(job,job_id='atrium-'+str(258).zfill(26));unknownpath=directory/(unknown['job_id']+'.json');c.persist(unknownpath,{'job':unknown,'state':'cleanup_unknown'})
    c.prune_records(root);self.assertEqual(len(list(directory.glob('*.json'))),257);self.assertTrue(unknownpath.exists())
   finally:os.close(lock)

FIXTURE=r'''
import json,sys,os,pathlib,time,hashlib,tarfile,io
root=pathlib.Path(__file__).parent.parent
state=root/'fake/state.json'
args=sys.argv[3:]
items=json.loads(state.read_text()) if state.exists() else {}
def save():state.write_text(json.dumps(items))
def find(identity):return next((v for k,v in items.items() if identity in (k,v['Id'])),None)
if args[0]=='info':print('29');sys.exit()
if args[:2]==['image','inspect']:print(json.dumps([args[2]]));sys.exit()
if args[0]=='create':
 name=args[args.index('--name')+1];identity=hashlib.sha256(name.encode()).hexdigest()
 labels=dict(args[i+1].split('=',1) for i,a in enumerate(args) if a=='--label')
 h={'NetworkMode':'none','ReadonlyRootfs':True,'Privileged':False,'Memory':536870912,'MemorySwap':536870912,'NanoCpus':1000000000,'PidsLimit':128,'CapDrop':['ALL'],'SecurityOpt':['no-new-privileges=true'],'LogConfig':{'Type':'none'},'Tmpfs':{'/tmp':'rw,exec,nosuid,nodev,size=384m,mode=1777','/work':'rw,nosuid,nodev,size=32m,mode=1777'}}
 items[name]={'Id':identity,'Config':{'Labels':labels,'User':'65532:65532'},'HostConfig':h,'Mounts':[],'State':{'Status':'created','Running':False,'ExitCode':0,'OOMKilled':False}}
 save();print(identity);sys.exit()
if args[:2]==['container','ls']:
 name=args[args.index('--filter')+1][7:-1]
 if name in items:print(json.dumps({'Names':name,'ID':items[name]['Id']}))
 sys.exit()
if args[0]=='inspect':
 item=find(args[1])
 if item is None:sys.exit(1)
 print(json.dumps([item]));sys.exit()
if args[0]=='rm':
 item=find(args[-1]);items={k:v for k,v in items.items() if v is not item};save();sys.exit()
if args[0]=='start':
 item=find(args[-1]);data=sys.stdin.buffer.read();item['State']['Running']=True;item['State']['Status']='running';save()
 (root/'fake/started').write_text(str(os.getpid()))
 (root/'fake/supervisor').write_text(str(os.getppid()))
 with tarfile.open(fileobj=io.BytesIO(data)) as t:content=b''.join(t.extractfile(m).read() for m in t.getmembers() if m.isfile())
 if b'FIXTURE_HANG' in content:time.sleep(60)
 code=1 if b'return a-b' in content else 0
 item['State'].update({'Running':False,'Status':'exited','ExitCode':code});save();print('{"fixture":true}');sys.exit(code)
sys.exit(2)
'''

class ProcessTests(unittest.TestCase):
 def setup_root(self,root):
  for d in ['bin','fake','home','tmp','colima/atrium-runner','docker']:(root/d).mkdir(parents=True,exist_ok=True)
  for name in ['bin/colima','bin/limactl','colima/atrium-runner/colima.yaml','docker/config.json']:(root/name).write_text('{}')
  (root/'bin/docker').write_text('#!'+sys.executable+'\n'+FIXTURE);(root/'bin/docker').chmod(0o700)
  (root/c.r.MARKER).write_text('');(root/'runner-lock.json').write_bytes((c.HERE/'runner-lock.json').read_bytes());c.r.attest(root)
 def launch(self,root,req):
  p=subprocess.Popen([sys.executable,str(c.HERE/'runner-job.py'),'--root',str(root)],stdin=subprocess.PIPE,stdout=subprocess.PIPE,stderr=subprocess.PIPE,start_new_session=True)
  p.stdin.write(json.dumps(req).encode());p.stdin.close();return p
 def wait_marker(self,path,p):
  end=time.monotonic()+10
  while time.monotonic()<end:
   if path.exists():return
   if p.poll() is not None:self.fail('controller exited before fixture ready: '+p.stderr.read().decode())
   time.sleep(.02)
  self.fail('fixture readiness deadline')
 def wait_record(self,root,job):
  path=root/'jobs'/job['owner_id']/(job['job_id']+'.json');end=time.monotonic()+15
  while time.monotonic()<end:
   if path.exists():
    value=c.decode(path.read_bytes())
    if value.get('state')=='terminal':return value
   time.sleep(.05)
  self.fail('terminal record deadline')
 def test_cli_startup_gate_precedes_reservation_and_docker(self):
  for raw in [b'{"schema":1,"start_pending":true}',b'{"schema":1}',b'{"schema":1,"start_pending":false,"start_pending":false}',b'invalid JSON']:
   with self.subTest(raw=raw),tempfile.TemporaryDirectory() as d:
    root=Path(d).resolve();self.setup_root(root);c.mkdir_private(root/'service');c.r.write_bytes(root/'service/state.json',raw)
    req=request();result=subprocess.run([sys.executable,'-I','-B',str(c.HERE/'runner-job.py'),'--root',str(root)],input=json.dumps(req).encode(),capture_output=True,timeout=15)
    self.assertNotEqual(result.returncode,0);self.assertEqual(result.stderr,b'runner_controller_failed\n')
    self.assertFalse((root/'jobs'/req['job']['owner_id']).exists(),'run must not reserve a job')
    self.assertFalse((root/'fake/state.json').exists(),'run must not invoke Docker create')
    self.assertFalse((root/'fake/started').exists())
 def test_cli_recovery_allowed_during_pending_start_only_removes_owned(self):
  with tempfile.TemporaryDirectory() as d:
   root=Path(d).resolve();self.setup_root(root);c.mkdir_private(root/'service');c.persist(root/'service/state.json',{'schema':1,'start_pending':True})
   req=request();job=req['job'];owned=c.container_name(job,'baseline');other='unrelated-container'
   items={owned:{'Id':'a'*64,'Config':{'Labels':c.labels(job,'baseline')}},other:{'Id':'b'*64,'Config':{'Labels':{}}}}
   (root/'fake/state.json').write_text(json.dumps(items))
   recover={'schema':1,'operation':'recover','job':job}
   result=subprocess.run([sys.executable,'-I','-B',str(c.HERE/'runner-job.py'),'--root',str(root)],input=json.dumps(recover).encode(),capture_output=True,timeout=15)
   self.assertEqual(result.returncode,0,result.stderr);response=c.decode(result.stdout)
   self.assertEqual(response['outcome'],'recovered');self.assertTrue(response['cleanup_confirmed'])
   self.assertEqual(json.loads((root/'fake/state.json').read_text()),{other:items[other]})
   self.assertFalse((root/'fake/started').exists())
 def test_two_phases_real_controller_fake_docker(self):
  with tempfile.TemporaryDirectory() as d:
   root=Path(d).resolve();self.setup_root(root);req=request();p=self.launch(root,req);p.wait(timeout=15);out=p.stdout.read();err=p.stderr.read();p.stdout.close();p.stderr.close()
   self.assertEqual(p.returncode,0,err);result=c.decode(out);self.assertTrue(result['cleanup_confirmed']);self.assertEqual(result['outcome'],'completed');self.assertEqual(result['baseline']['exit_code'],1);self.assertEqual(result['candidate']['exit_code'],0)
   for phase in ['baseline','candidate']:
    data=base64.b64decode(result[phase]['output_b64'],validate=True);self.assertEqual(hashlib.sha256(data).hexdigest(),result[phase]['output_sha256'])
   self.assertEqual(json.loads((root/'fake/state.json').read_text()),{})
 def test_parent_group_kill_keeps_watchdog_and_cleanup(self):
  with tempfile.TemporaryDirectory() as d:
   root=Path(d).resolve();self.setup_root(root);req=request(3);payload=c.decode(req['payload_json']);payload['baseline'][0]['content']+='// FIXTURE_HANG';req=rebound(req,payload);p=self.launch(root,req)
   self.wait_marker(root/'fake/started',p);os.killpg(p.pid,signal.SIGKILL);p.wait(timeout=5)
   record=self.wait_record(root,req['job']);self.assertTrue(record['report']['cleanup_confirmed']);self.assertEqual(record['report']['outcome'],'timeout');self.assertEqual(json.loads((root/'fake/state.json').read_text()),{})
   p.stdout.close();p.stderr.close()
 def test_recover_cancels_live_supervisor(self):
  with tempfile.TemporaryDirectory() as d:
   root=Path(d).resolve();self.setup_root(root);req=request();payload=c.decode(req['payload_json']);payload['baseline'][0]['content']+='// FIXTURE_HANG';req=rebound(req,payload);p=self.launch(root,req);self.wait_marker(root/'fake/started',p)
   recover={'schema':1,'operation':'recover','job':req['job']}
   result=subprocess.run([sys.executable,str(c.HERE/'runner-job.py'),'--root',str(root)],input=json.dumps(recover).encode(),capture_output=True,timeout=15)
   self.assertEqual(result.returncode,0,result.stderr);self.assertEqual(c.decode(result.stdout)['outcome'],'recovered');self.assertTrue(c.decode(result.stdout)['cleanup_confirmed']);p.wait(timeout=5);p.stdout.close();p.stderr.close()
 def test_docker_child_inherits_lock_after_supervisor_kill(self):
  with tempfile.TemporaryDirectory() as d:
   root=Path(d).resolve();self.setup_root(root);req=request();payload=c.decode(req['payload_json']);payload['baseline'][0]['content']+='// FIXTURE_HANG';req=rebound(req,payload);p=self.launch(root,req);self.wait_marker(root/'fake/started',p)
   child=int((root/'fake/started').read_text());supervisor=int((root/'fake/supervisor').read_text());os.kill(supervisor,signal.SIGKILL);p.wait(timeout=5)
   try:
    with self.assertRaises(c.ControllerError):c.acquire_lock(root)
   finally:os.kill(child,signal.SIGKILL)
   end=time.monotonic()+5
   while True:
    try:lock=c.acquire_lock(root);break
    except c.ControllerError:
     if time.monotonic()>end:raise
     time.sleep(.02)
   os.close(lock);p.stdout.close();p.stderr.close()
if __name__=='__main__':unittest.main()
