#!/usr/bin/env python3
"""Download one pinned public OCI image on the host; never extract or execute layers."""
import argparse, hashlib, importlib.util, json, os, pathlib, re, tarfile, urllib.request
HERE=pathlib.Path(__file__).resolve().parent
spec=importlib.util.spec_from_file_location('runner',HERE/'runner.py');r=importlib.util.module_from_spec(spec);spec.loader.exec_module(r)
class Redirect(urllib.request.HTTPRedirectHandler):
 def redirect_request(self,req,fp,code,msg,headers,newurl):
  if not newurl.startswith('https://'):raise ValueError('non-HTTPS registry redirect')
  result=super().redirect_request(req,fp,code,msg,headers,newurl)
  result.remove_header('Authorization')
  return result

def main():
 p=argparse.ArgumentParser();p.add_argument('--root',required=True);a=p.parse_args();root=r.validate_root(pathlib.Path(a.root));os.umask(0o077)
 lock=json.loads((HERE/'runner-lock.json').read_text());ref=lock['go_image']['reference'];manifest_digest=ref.split('@')[1]
 opener=urllib.request.build_opener(Redirect)
 with opener.open('https://auth.docker.io/token?service=registry.docker.io&scope=repository:library/golang:pull',timeout=60) as response:token=json.load(response)['token']
 directory=root/'downloads/go-oci';r.regular(directory).mkdir(exist_ok=True);blobs=r.regular(directory/'blobs/sha256');blobs.mkdir(parents=True,exist_ok=True)
 total=0
 def fetch(digest,kind='blobs',expected_size=None):
  nonlocal total
  if not re.fullmatch(r'sha256:[0-9a-f]{64}',digest):raise ValueError('invalid digest')
  file=r.regular(blobs/digest[7:])
  if file.exists():
   if r.digest(file)!=digest[7:] or (expected_size is not None and file.stat().st_size!=expected_size):raise ValueError('cached blob mismatch')
   total+=file.stat().st_size
   if total>2*1024**3:raise ValueError('total image size limit')
   return file
  headers={'Authorization':'Bearer '+token,'Accept':'application/vnd.oci.image.manifest.v1+json'}
  req=urllib.request.Request('https://registry-1.docker.io/v2/library/golang/'+kind+'/'+digest,headers=headers)
  h=hashlib.sha256();size=0
  with opener.open(req,timeout=60) as src,r.atomic_output(file) as dst:
   while data:=src.read(1024*1024):
    size+=len(data);total+=len(data)
    if size>512*1024**2 or total>2*1024**3:raise ValueError('image download size limit')
    h.update(data);dst.write(data)
   if h.hexdigest()!=digest[7:] or (expected_size is not None and size!=expected_size):raise ValueError('registry blob integrity mismatch')
  print('verified_blob',digest,'bytes',size,flush=True)
  return file
 manifest_path=fetch(manifest_digest,'manifests');manifest=json.loads(r.read_bytes(manifest_path))
 if manifest.get('mediaType')!='application/vnd.oci.image.manifest.v1+json' or len(manifest['layers'])>32:raise ValueError('unexpected manifest')
 descriptors=[manifest['config'],*manifest['layers']]
 for item in descriptors:fetch(item['digest'],expected_size=item['size'])
 config=json.loads(r.read_bytes(blobs/manifest['config']['digest'][7:]))
 if config.get('architecture')!='arm64' or config.get('os')!='linux':raise ValueError('platform mismatch')
 r.write_bytes(directory/'oci-layout',b'{"imageLayoutVersion":"1.0.0"}')
 index={'schemaVersion':2,'mediaType':'application/vnd.oci.image.index.v1+json','manifests':[{'mediaType':manifest['mediaType'],'digest':manifest_digest,'size':manifest_path.stat().st_size,'platform':{'architecture':'arm64','os':'linux'},'annotations':{'io.containerd.image.name':'docker.io/library/'+ref,'org.opencontainers.image.ref.name':'1.26.10-bookworm'}}]}
 r.write_bytes(directory/'index.json',json.dumps(index,separators=(',',':')).encode())
 archive=r.regular(root/'downloads/go-oci.tar')
 with r.atomic_output(archive) as archive_file,tarfile.open(fileobj=archive_file,mode='w') as tar:
  for name in ['oci-layout','index.json','blobs/sha256/'+manifest_digest[7:],*['blobs/sha256/'+d['digest'][7:] for d in descriptors]]:tar.add(r.regular(directory/name),arcname=name,recursive=False)
 r.docker(root,['image','load','--input',str(archive)],timeout=900)
 digests=json.loads(r.docker(root,['image','inspect',ref,'--format','{{json .RepoDigests}}'],capture_output=True).stdout)
 if not any(d.endswith('@'+manifest_digest) for d in digests):raise ValueError('loaded image digest mismatch')
 print(json.dumps({'reference':ref,'verified_download_bytes':total,'archive_sha256':r.digest(archive),'loaded_digest_verified':True}))
if __name__=='__main__':main()
