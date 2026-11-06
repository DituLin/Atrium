import importlib.util, io, json, os, pathlib, stat, tarfile, tempfile, unittest
from unittest import mock
SPEC=importlib.util.spec_from_file_location('runner',pathlib.Path(__file__).with_name('runner.py'))
r=importlib.util.module_from_spec(SPEC);SPEC.loader.exec_module(r)
class RunnerTests(unittest.TestCase):
 def test_environment_is_explicit(self):
  os.environ['SSH_AUTH_SOCK']='/synthetic/socket';os.environ['SECRET']='synthetic'
  e=r.environment(pathlib.Path('/tmp/dedicated'))
  self.assertNotIn('SECRET',e);self.assertNotIn('SSH_AUTH_SOCK',e);self.assertNotIn('DOCKER_HOST',e)
  self.assertEqual(e['HOME'],'/tmp/dedicated/home');self.assertEqual(e['DOCKER_CONFIG'],'/tmp/dedicated/docker')
 def test_symlink_ancestor_rejected(self):
  with tempfile.TemporaryDirectory() as d:
   p=pathlib.Path(d).resolve();(p/'link').symlink_to(p,target_is_directory=True)
   with self.assertRaises(ValueError):r.regular(p/'link/child')
 def test_archive_traversal_and_links_rejected(self):
  for name,kind in [('../escape',tarfile.REGTYPE),('/absolute',tarfile.REGTYPE),('link',tarfile.SYMTYPE)]:
   with self.subTest(name=name),tempfile.TemporaryDirectory() as d:
    p=pathlib.Path(d).resolve();a=p/'a.tgz'
    with tarfile.open(a,'w:gz') as t:
     m=tarfile.TarInfo(name);m.type=kind;m.linkname='/synthetic/private';t.addfile(m,io.BytesIO())
    with self.assertRaises(ValueError):r.extract(a,p/'out')
 def test_only_exact_documentation_link_is_skipped(self):
  with tempfile.TemporaryDirectory() as d:
   p=pathlib.Path(d).resolve();a=p/'lima.tgz';out=p/'out';out.mkdir()
   with tarfile.open(a,'w:gz') as t:
    m=tarfile.TarInfo('./share/doc/lima/templates');m.type=tarfile.SYMTYPE;m.linkname='../../lima/templates';t.addfile(m)
    m=tarfile.TarInfo('bin/limactl');m.size=2;t.addfile(m,io.BytesIO(b'ok'))
   r.extract(a,out);self.assertEqual((out/'bin/limactl').read_bytes(),b'ok');self.assertFalse((out/'share/doc/lima/templates').exists())
 def test_installed_binary_tampering_rejected(self):
  with tempfile.TemporaryDirectory() as d:
   p=pathlib.Path(d).resolve()
   for name in ['bin/colima','bin/limactl','bin/docker','colima/atrium-runner/colima.yaml','docker/config.json']:
    f=p/name;f.parent.mkdir(parents=True,exist_ok=True);f.write_text('synthetic')
   r.attest(p);r.verify(p);(p/'bin/docker').write_text('changed')
   with self.assertRaises(ValueError):r.verify(p)
 def test_checksum_failure_never_executes(self):
  with tempfile.TemporaryDirectory() as d:
   p=pathlib.Path(d).resolve()/'cached';p.write_text('wrong')
   with self.assertRaises(ValueError):r.download({'sha256':'0'*64},p)
 def test_configuration_no_mounts_or_context_activation(self):
  text=(r.HERE/'runner-colima.yaml').read_text()
  for line in ['mounts: null','forwardAgent: false','sshConfig: false','autoActivate: false','portForwarder: none','rootDisk: 4','disk: 8','cpu: 2','memory: 4']:self.assertIn(line,text)
class WriteSecurityTests(unittest.TestCase):
 def test_all_metadata_leaf_links_rejected_without_outside_write(self):
  for name in ['runner-lock.json','downloads/go-oci/oci-layout','downloads/go-oci/index.json','downloads/go-oci.tar','evidence/canary.json','installed-files.json']:
   with self.subTest(name=name),tempfile.TemporaryDirectory() as d:
    base=pathlib.Path(d).resolve();outside=base/'outside';outside.write_bytes(b'unchanged')
    target=base/'runner'/name;target.parent.mkdir(parents=True);target.symlink_to(outside)
    with self.assertRaises(ValueError):r.write_bytes(target,b'overwritten')
    self.assertEqual(outside.read_bytes(),b'unchanged')
 def test_metadata_parent_symlink_rejected(self):
  with tempfile.TemporaryDirectory() as d:
   base=pathlib.Path(d).resolve();outside=base/'outside';outside.mkdir();root=base/'runner';root.mkdir();(root/'evidence').symlink_to(outside,target_is_directory=True)
   with self.assertRaises(OSError):r.write_bytes(root/'evidence/canary.json',b'bad')
   self.assertEqual(list(outside.iterdir()),[])
 def test_fifo_and_directory_leaf_rejected(self):
  with tempfile.TemporaryDirectory() as d:
   base=pathlib.Path(d).resolve();fifo=base/'fifo';os.mkfifo(fifo);directory=base/'directory';directory.mkdir()
   for path in [fifo,directory]:
    with self.subTest(path=path):
     with self.assertRaises(ValueError):r.write_bytes(path,b'bad')
     with self.assertRaises(ValueError):r.read_bytes(path)
 def test_atomic_private_write_and_rollback(self):
  with tempfile.TemporaryDirectory() as d:
   base=pathlib.Path(d).resolve();p=base/'report';p.write_bytes(b'old');p.chmod(0o644)
   with self.assertRaises(RuntimeError):
    with r.atomic_output(p) as f:f.write(b'partial');raise RuntimeError('synthetic failure')
   self.assertEqual(p.read_bytes(),b'old');self.assertEqual(list(base.iterdir()),[p])
   r.write_bytes(p,b'new');self.assertEqual(p.read_bytes(),b'new');self.assertEqual(stat.S_IMODE(p.stat().st_mode),0o600)
 def test_hardlink_destination_is_replaced_not_modified(self):
  with tempfile.TemporaryDirectory() as d:
   base=pathlib.Path(d).resolve();outside=base/'outside';outside.write_bytes(b'old');p=base/'copy';os.link(outside,p)
   r.write_bytes(p,b'new');self.assertEqual(outside.read_bytes(),b'old');self.assertEqual(p.read_bytes(),b'new')
 def test_root_validation_enforces_identity_before_verification(self):
  with tempfile.TemporaryDirectory() as d:
   root=pathlib.Path(d).resolve();lock={'schema':1};r.write_bytes(root/r.MARKER,b'');r.write_bytes(root/'runner-lock.json',json.dumps(lock).encode())
   with mock.patch.object(r,'verify') as verify:
    self.assertEqual(r.validate_root(root,lock),root);verify.assert_called_once()
    root.chmod(0o755)
    with self.assertRaises(ValueError):r.validate_root(root,lock)
    root.chmod(0o700)
    with self.assertRaises(ValueError):r.validate_root(root,{'schema':2})
    (root/r.MARKER).unlink();(root/r.MARKER).symlink_to(root/'runner-lock.json')
    with self.assertRaises(ValueError):r.validate_root(root,lock)
   with self.assertRaises(ValueError):r.validate_root(pathlib.Path('relative'),lock)
 def test_oci_loader_rejects_unowned_root_before_network(self):
  spec=importlib.util.spec_from_file_location('fetch',r.HERE/'runner-fetch-image.py');f=importlib.util.module_from_spec(spec);spec.loader.exec_module(f)
  with tempfile.TemporaryDirectory() as d,mock.patch('sys.argv',['fetch','--root',str(pathlib.Path(d).resolve())]),mock.patch.object(f.urllib.request,'build_opener') as network:
   with self.assertRaises(FileNotFoundError):f.main()
   network.assert_not_called()
if __name__=='__main__':unittest.main()
