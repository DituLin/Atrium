import copy
import fcntl
import importlib.util
import json
import os
from pathlib import Path
import signal
import subprocess
import sys
import tempfile
import time
import unittest
from unittest import mock
SPEC = importlib.util.spec_from_file_location('service', Path(__file__).with_name('runner-service.py'))
s = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(s)


def fixture(root, state='Running'):
    colima = {'name': s.r.PROFILE, 'status': state, 'arch': 'aarch64', 'runtime': 'docker', 'cpus': 2, 'memory': 4*1024**3, 'disk': 8*1024**3}
    config = {'ssh': {}, 'env': dict.fromkeys(s.PROXIES, ''), 'containerd': {}, 'portForwards': [
        {'guestSocket': '/var/run/docker.sock', 'hostSocket': str(root/'colima'/s.r.PROFILE/'docker.sock')},
        {'guestSocket': '/var/run/containerd/containerd.sock', 'hostSocket': str(root/'colima'/s.r.PROFILE/'containerd.sock')},
        {'ignore': True, 'proto': 'any', 'guestPortRange': [1,65535]}],
        'networks': [{'lima': 'user-v2'}], 'additionalDisks': [{'name': 'colima-'+s.r.PROFILE, 'format': False}]}
    lima = {'name': 'colima-'+s.r.PROFILE, 'status': state, 'vmType': 'vz', 'arch': 'aarch64', 'cpus': 2, 'memory': 4*1024**3, 'disk': 4*1024**3, 'config': config}
    return colima, lima


class FakeCommands:
    def __init__(self, root, state='Running'):
        self.root = root
        self.colima, self.lima = fixture(root, state)
        self.calls = []
        self.start_error = None
        self.image_missing = False
        self.docker_error = False
    def call(self, binary, args, seconds=15):
        self.calls.append((binary, args, seconds))
        if args[0] == 'start':
            persisted = s.read_json(self.root/'service/state.json')
            assert persisted['start_pending'] is True
            if self.start_error:
                raise s.ServiceError(self.start_error)
            self.colima['status'] = self.lima['status'] = 'Running'
            return b''
        return json.dumps(self.colima if binary == 'colima' else self.lima).encode()
    def docker(self, args):
        self.calls.append(('docker', args, 15))
        if self.docker_error:
            raise s.ServiceError('command_failed')
        if args[0] == 'info':
            return b'{"OSType":"linux","Architecture":"aarch64","NCPU":2,"CgroupVersion":"2"}'
        ref = json.loads((s.HERE/'runner-lock.json').read_text())['go_image']['reference']
        return json.dumps([] if self.image_missing else [ref]).encode()


class LifecycleTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.root = Path(self.temp.name).resolve()
        s.c.mkdir_private(self.root/'service')
        for relative in ['lima/colima-atrium-runner/disk', 'lima/colima-atrium-runner/lima.yaml', 'lima/_disks/colima-atrium-runner/datadisk']:
            path = self.root/relative
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text('synthetic')
        self.commands = FakeCommands(self.root)
    def tearDown(self):
        self.temp.cleanup()
    def ensure(self):
        with mock.patch.object(s.r, 'validate_root', return_value=self.root):
            return s.ensure(self.root, self.commands, 10000)
    def starts(self):
        return [args for _,args,_ in self.commands.calls if args[0] == 'start']
    def test_running_only_probes_and_private_status(self):
        result = self.ensure()
        self.assertEqual(result['state'], 'ready')
        self.assertEqual(self.starts(), [])
        self.assertEqual((self.root/'service/status.json').stat().st_mode & 0o777, 0o600)
        self.assertNotIn(str(self.root), json.dumps(result))
        self.assertTrue(result['docker_ready'] and result['image_ready'] and result['isolation_verified'])
    def test_stopped_starts_once_fixed_flags_then_verifies(self):
        self.commands = FakeCommands(self.root, 'Stopped')
        result = self.ensure()
        self.assertEqual(result['state'], 'ready')
        self.assertEqual(len(self.starts()), 1)
        self.assertIn('--save-config=false', self.starts()[0])
        self.assertIn('--template=false', self.starts()[0])
        self.assertNotIn('pull', str(self.commands.calls))
        self.assertFalse(s.read_json(self.root/'service/state.json')['start_pending'])
    def test_pending_stopped_never_retries(self):
        self.commands = FakeCommands(self.root, 'Stopped')
        state = s.load_state(self.root,10000);state['start_pending'] = True
        s.save(self.root/'service/state.json',state)
        result = self.ensure()
        self.assertEqual(result['reason'],'startup_unknown');self.assertEqual(self.starts(),[])
        self.assertTrue(s.read_json(self.root/'service/state.json')['start_pending'])
    def test_pending_running_remains_unknown(self):
        state=s.load_state(self.root,10000);state['start_pending']=True;s.save(self.root/'service/state.json',state)
        self.assertEqual(self.ensure()['reason'],'startup_unknown')
        self.assertTrue(s.read_json(self.root/'service/state.json')['start_pending'])
    def test_unknown_mismatch_and_missing_never_start(self):
        for state in ['Broken','Starting','Unknown','']:
            self.commands=FakeCommands(self.root,state)
            self.assertEqual(self.ensure()['reason'],'vm_state_unknown');self.assertEqual(self.starts(),[])
        self.commands=FakeCommands(self.root,'Stopped');self.commands.colima['status']='Running'
        self.assertEqual(self.ensure()['reason'],'vm_state_unknown');self.assertEqual(self.starts(),[])
        self.commands=FakeCommands(self.root,'Stopped');self.commands.lima['name']='other'
        self.assertEqual(self.ensure()['reason'],'vm_missing');self.assertEqual(self.starts(),[])
    def test_isolation_mismatch_never_start(self):
        self.commands=FakeCommands(self.root,'Stopped');self.commands.lima['config']['mounts']=[{'location':'private'}]
        self.assertEqual(self.ensure()['reason'],'isolation_mismatch');self.assertEqual(self.starts(),[])
    def test_required_disk_missing_never_start(self):
        self.commands=FakeCommands(self.root,'Stopped');(self.root/'lima/colima-atrium-runner/disk').unlink()
        self.assertEqual(self.ensure()['reason'],'vm_disk_missing');self.assertEqual(self.starts(),[])
    def test_start_timeout_stays_pending_and_bounded(self):
        self.commands=FakeCommands(self.root,'Stopped');self.commands.start_error='command_timeout'
        self.assertEqual(self.ensure()['reason'],'command_timeout')
        self.assertTrue(s.read_json(self.root/'service/state.json')['start_pending'])
        self.assertEqual(self.ensure()['reason'],'startup_unknown');self.assertEqual(len(self.starts()),1)
    def test_rate_limit_and_backoff_only_prevent_start(self):
        state=s.load_state(self.root,10000);state['starts']=[9500,9600,9700];s.save(self.root/'service/state.json',state)
        self.commands=FakeCommands(self.root,'Stopped')
        self.assertEqual(self.ensure()['state'],'backoff');self.assertEqual(self.starts(),[])
        self.commands=FakeCommands(self.root,'Running')
        self.assertEqual(self.ensure()['state'],'ready')
    def test_unavailable_docker_or_image_never_pull_or_restart(self):
        self.commands.docker_error=True
        self.assertEqual(self.ensure()['reason'],'command_failed');self.assertEqual(self.starts(),[])
        self.commands.docker_error=False;self.commands.image_missing=True
        self.assertEqual(self.ensure()['reason'],'image_unavailable');self.assertEqual(self.starts(),[])
    def test_state_clock_and_symlink_rejected(self):
        state=s.load_state(self.root,10000);state['starts']=[10001];s.save(self.root/'service/state.json',state)
        with self.assertRaises(s.ServiceError):self.ensure()
        (self.root/'service/state.json').unlink();(self.root/'service/state.json').symlink_to(self.root/'lima/colima-atrium-runner/lima.yaml')
        with self.assertRaises(ValueError):self.ensure()
    def test_abandoned_status_temps_bounded_and_no_symlink_follow(self):
        temp=self.root/'service'/('.status.json.'+'a'*32+'.tmp')
        s.r.write_bytes(temp,b'partial')
        s.clean_atomic_temps(self.root);self.assertFalse(temp.exists())
        temp.symlink_to(self.root/'lima/colima-atrium-runner/disk')
        with self.assertRaises(s.ServiceError):s.clean_atomic_temps(self.root)
        self.assertEqual((self.root/'lima/colima-atrium-runner/disk').read_text(),'synthetic')
    def test_lifecycle_lock_excludes_peer(self):
        lock=s.lifecycle_lock(self.root)
        try:
            with self.assertRaises(s.ServiceError):s.lifecycle_lock(self.root)
        finally:os.close(lock)


class CommandTests(unittest.TestCase):
    def test_output_and_time_limits_no_raw_errors(self):
        with tempfile.TemporaryDirectory() as d:
            root=Path(d).resolve();(root/'bin').mkdir()
            script=root/'bin/probe';script.write_text('#!'+sys.executable+'\nimport time\nprint("x"*70000)\n');script.chmod(0o700)
            commands=s.Commands(root)
            with self.assertRaisesRegex(s.ServiceError,'command_output_limit'):commands.call('probe',[],2)
            script.write_text('#!'+sys.executable+'\nimport time\ntime.sleep(5)\n')
            started=time.monotonic()
            with self.assertRaisesRegex(s.ServiceError,'command_timeout'):commands.call('probe',[],.1)
            self.assertLess(time.monotonic()-started,3)
    def test_cli_never_inherits_locks(self):
        with tempfile.TemporaryDirectory() as d:
            root=Path(d).resolve();(root/'bin').mkdir();lock=s.c.acquire_lock(root)
            script=root/'bin/probe';script.write_text('#!'+sys.executable+'\nimport os,sys\ntry: os.fstat(int(sys.argv[1])); print("present")\nexcept OSError: print("absent")\n');script.chmod(0o700)
            try:self.assertEqual(s.Commands(root).call('probe',[str(lock)]).strip(),b'absent')
            finally:os.close(lock)

class SupervisorProcessTests(unittest.TestCase):
    def setup_root(self,root):
        for folder in ['bin','home','tmp','colima/atrium-runner','docker','lima/colima-atrium-runner','lima/_disks/colima-atrium-runner']:
            (root/folder).mkdir(parents=True,exist_ok=True)
        colima,lima=fixture(root,'Stopped')
        (root/'fixture.json').write_text(json.dumps({'colima':colima,'lima':lima}))
        ref=json.loads((s.HERE/'runner-lock.json').read_text())['go_image']['reference']
        code = """import sys,os,time,json,pathlib
root=pathlib.Path(__file__).parent.parent
name=pathlib.Path(__file__).name;args=sys.argv[1:]
v=json.loads((root/'fixture.json').read_text())
if name=='colima' and args[0]=='start':
 (root/'child.pid').write_text(str(os.getpid()));(root/'supervisor.pid').write_text(str(os.getppid()))
 time.sleep(1)
 v['colima']['status']=v['lima']['status']='Running'
 (root/'fixture.json').write_text(json.dumps(v));(root/'finished').write_text('yes');sys.exit()
if name in ('colima','limactl'):print(json.dumps(v['colima' if name=='colima' else 'lima']));sys.exit()
if 'info' in args:print(json.dumps({'OSType':'linux','Architecture':'aarch64','NCPU':2,'CgroupVersion':'2'}))
else:print(json.dumps([REF]))
""".replace('REF',repr(ref))
        for name in ['colima','limactl','docker']:
            (root/'bin'/name).write_text('#!'+sys.executable+'\n'+code);(root/'bin'/name).chmod(0o700)
        for relative in ['colima/atrium-runner/colima.yaml','docker/config.json','lima/colima-atrium-runner/disk','lima/colima-atrium-runner/lima.yaml','lima/_disks/colima-atrium-runner/datadisk']:
            (root/relative).write_text('{}')
        (root/s.r.MARKER).write_text('');(root/'runner-lock.json').write_bytes((s.HERE/'runner-lock.json').read_bytes());s.r.attest(root)
    def wait_for(self,predicate,process=None):
        deadline=time.monotonic()+10
        while not predicate():
            if process is not None and process.poll() is not None:self.fail('service exited before fixture ready')
            if time.monotonic()>deadline:self.fail('fixture readiness deadline')
            time.sleep(.02)
    def launch(self,root):
        return subprocess.Popen([sys.executable,str(s.HERE/'runner-service.py'),'--root',str(root)],stdout=subprocess.PIPE,stderr=subprocess.PIPE,start_new_session=True)
    def test_parent_group_kill_supervisor_finishes_and_releases_lock(self):
        with tempfile.TemporaryDirectory() as d:
            root=Path(d).resolve();self.setup_root(root);process=self.launch(root)
            try:
                self.wait_for(lambda:(root/'supervisor.pid').exists(),process)
                os.killpg(process.pid,signal.SIGKILL);process.wait(timeout=5)
                self.wait_for(lambda:(root/'service/status.json').exists() and s.read_json(root/'service/status.json')['state']=='ready')
                lock=s.c.acquire_lock(root);os.close(lock)
                self.assertFalse(s.read_json(root/'service/state.json')['start_pending'])
            finally:
                if process.poll() is None:process.kill();process.wait()
                process.stdout.close();process.stderr.close()
    def test_supervisor_kill_cli_has_no_lock_but_pending_blocks_jobs(self):
        with tempfile.TemporaryDirectory() as d:
            root=Path(d).resolve();self.setup_root(root);process=self.launch(root)
            try:
                self.wait_for(lambda:(root/'supervisor.pid').exists(),process)
                os.kill(int((root/'supervisor.pid').read_text()),signal.SIGKILL);process.wait(timeout=5)
                lock=s.c.acquire_lock(root)
                try:
                    with self.assertRaisesRegex(s.c.ControllerError,'startup_pending'):s.c.check_service_start(root)
                finally:os.close(lock)
                self.wait_for(lambda:(root/'finished').exists())
                result=s.ensure(root,FakeCommands(root,'Running'))
                self.assertEqual(result['reason'],'startup_unknown')
                with self.assertRaisesRegex(s.c.ControllerError,'startup_pending'):s.c.check_service_start(root)
            finally:
                if process.poll() is None:process.kill();process.wait()
                process.stdout.close();process.stderr.close()

if __name__=='__main__':unittest.main()
