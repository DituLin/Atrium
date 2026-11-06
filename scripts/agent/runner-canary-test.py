import importlib.util, pathlib, tempfile, sys, unittest
from unittest import mock
spec=importlib.util.spec_from_file_location('canary',pathlib.Path(__file__).with_name('runner-canary.py'));c=importlib.util.module_from_spec(spec);spec.loader.exec_module(c)
class CaptureTests(unittest.TestCase):
 def fixture(self,root,body):
  (root/'bin').mkdir();p=root/'bin/docker';p.write_text('#!'+sys.executable+'\n'+body);p.chmod(0o700)
 def test_input_transfer_cannot_block_timeout(self):
  with tempfile.TemporaryDirectory() as d:
   root=pathlib.Path(d).resolve();self.fixture(root,'import time\ntime.sleep(30)\n')
   code,out,why=c.capture(root,[],b'x'*1048576,timeout=.2)
   self.assertEqual(why,'timeout');self.assertNotEqual(code,0)
 def test_output_is_bounded(self):
  with tempfile.TemporaryDirectory() as d:
   root=pathlib.Path(d).resolve();self.fixture(root,'import os\nwhile True:os.write(1,b"x"*8192)\n')
   code,out,why=c.capture(root,[],limit=1024)
   self.assertEqual(why,'output_limit');self.assertEqual(len(out),1024)
 def test_synthetic_input_round_trip(self):
  with tempfile.TemporaryDirectory() as d:
   root=pathlib.Path(d).resolve();self.fixture(root,'import sys\nsys.stdout.buffer.write(sys.stdin.buffer.read())\n')
   code,out,why=c.capture(root,[],b'synthetic')
   self.assertEqual((code,out,why),(0,b'synthetic',None))
class CanaryWriteSecurityTests(unittest.TestCase):
 def test_secret_is_unique_exclusive_and_preserves_existing_file(self):
  with tempfile.TemporaryDirectory() as d:
   root=pathlib.Path(d).resolve();existing=root/'synthetic-host-secret';existing.write_bytes(b'keep')
   secret,original=c.create_secret(root);self.assertEqual(secret.read_bytes(),original);self.assertNotEqual(secret,existing);self.assertEqual(existing.read_bytes(),b'keep')
   collision=root/'synthetic-host-secret-fixed';collision.write_bytes(b'keep too')
   with mock.patch.object(c.uuid,'uuid4',return_value=mock.Mock(hex='fixed')):
    with self.assertRaises(FileExistsError):c.create_secret(root)
   self.assertEqual(collision.read_bytes(),b'keep too')
 def test_evidence_leaf_and_parent_symlinks_preserve_outside(self):
  for parent in [False,True]:
   with self.subTest(parent=parent),tempfile.TemporaryDirectory() as d:
    base=pathlib.Path(d).resolve();root=base/'runner';root.mkdir();outside=base/'outside';outside.mkdir();target=outside/'canary.json';target.write_bytes(b'keep')
    if parent:(root/'evidence').symlink_to(outside,target_is_directory=True)
    else:(root/'evidence').mkdir();(root/'evidence/canary.json').symlink_to(target)
    with self.assertRaises((ValueError,OSError)):c.save_evidence(root,{'fake':True})
    self.assertEqual(target.read_bytes(),b'keep')
 def test_canary_rejects_unowned_root_before_jobs(self):
  with tempfile.TemporaryDirectory() as d,mock.patch('sys.argv',['canary','--root',str(pathlib.Path(d).resolve())]),mock.patch.object(c,'job') as job,mock.patch.object(c.signal,'signal'):
   with self.assertRaises(FileNotFoundError):c.main()
   job.assert_not_called()
if __name__=='__main__':unittest.main()
