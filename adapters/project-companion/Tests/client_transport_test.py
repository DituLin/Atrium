#!/usr/bin/env python3
"""Synthetic TLS loopback only. Generates disposable keys; never uses real tokens."""
import argparse
from datetime import datetime, timedelta, timezone
import hashlib
import http.server
import os
from pathlib import Path
import ssl
import subprocess
import tempfile
import threading


def certificate(directory, name, san, start, end):
    root=directory/name;root.mkdir(mode=0o700)
    key=root/'key.pem';csr=root/'csr.pem';cert=root/'cert.pem'
    def run(*args):
        subprocess.run(['openssl',*map(str,args)],check=True,capture_output=True,timeout=15)
    run('req','-new','-newkey','ec','-pkeyopt','ec_paramgen_curve:P-256','-nodes','-keyout',key,'-out',csr,'-subj','/CN=127.0.0.1')
    key.chmod(0o600);(root/'index').write_text('');(root/'serial').write_text('01\n')
    config=root/'ca.cnf'
    config.write_text(f'''[ca]
default_ca=local
[local]
database={root}/index
new_certs_dir={root}
serial={root}/serial
default_md=sha256
policy=any
[any]
commonName=supplied
[extensions]
extendedKeyUsage=serverAuth
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature
'''+('subjectAltName='+san+'\n' if san else ''))
    run('ca','-selfsign','-batch','-notext','-config',config,'-keyfile',key,'-in',csr,'-out',cert,'-startdate',start.strftime('%Y%m%d%H%M%SZ'),'-enddate',end.strftime('%Y%m%d%H%M%SZ'),'-extensions','extensions')
    der=ssl.PEM_cert_to_DER_cert(cert.read_text())
    return cert,key,hashlib.sha256(der).hexdigest()


def main():
    parser=argparse.ArgumentParser();parser.add_argument('--binary',required=True);args=parser.parse_args()
    class Sink(http.server.BaseHTTPRequestHandler):
        hits=0
        def log_message(self,*_):pass
        def do_GET(self):
            type(self).hits+=1;self.send_response(200);self.end_headers()
        do_POST=do_GET
    sink=http.server.ThreadingHTTPServer(('127.0.0.1',0),Sink)
    threading.Thread(target=sink.serve_forever,daemon=True).start()
    counts={'tls_checks':0,'rejected_http_requests':0}
    try:
      with tempfile.TemporaryDirectory(prefix='atrium-client-tls-',dir='/private/tmp') as tmp:
        now=datetime.now(timezone.utc);root=Path(tmp)
        cases=[('valid','IP:127.0.0.1',now-timedelta(hours=1),now+timedelta(days=1)),('wrong_ip','IP:127.0.0.2',now-timedelta(hours=1),now+timedelta(days=1)),('dns_literal','DNS:127.0.0.1',now-timedelta(hours=1),now+timedelta(days=1)),('cn_only',None,now-timedelta(hours=1),now+timedelta(days=1)),('expired','IP:127.0.0.1',now-timedelta(days=2),now-timedelta(days=1)),('future','IP:127.0.0.1',now+timedelta(days=1),now+timedelta(days=2))]
        for name,san,start,end in cases:
          cert,key,pin=certificate(root,name,san,start,end)
          class Handler(http.server.BaseHTTPRequestHandler):
            mode='success';hits=0;auth=False;body_seen=False
            def log_message(self,*_):pass
            def do_POST(self):
                cls=type(self);cls.hits+=1;cls.auth=self.headers.get('Authorization')=='Bearer '+'a'*64
                body=self.rfile.read(int(self.headers.get('Content-Length','0')));cls.body_seen=bool(body)
                if self.path!='/api/project-companion/poll' or self.headers.get('Origin') or self.headers.get('Sec-Fetch-Site'):
                    self.send_response(400);self.end_headers();return
                if self.mode=='redirect':
                    self.send_response(302);self.send_header('Location',f'http://127.0.0.1:{sink.server_port}/sink');self.send_header('Content-Type','application/json');self.end_headers();return
                payload=b'x'*65537 if self.mode=='limit' else b'{"schema":1,"request":null}'
                self.send_response(401 if self.mode=='unauthorized' else 200);self.send_header('Content-Type','text/html' if self.mode=='type' else 'application/json');self.send_header('Content-Length',str(len(payload)));self.end_headers()
                try:self.wfile.write(payload)
                except (BrokenPipeError,ConnectionResetError):pass
          server=http.server.ThreadingHTTPServer(('127.0.0.1',0),Handler)
          context=ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER);context.minimum_version=ssl.TLSVersion.TLSv1_3;context.load_cert_chain(cert,key)
          server.socket=context.wrap_socket(server.socket,server_side=True)
          threading.Thread(target=server.serve_forever,daemon=True).start()
          try:
            checks=[('success','success',pin),('pin_rotation','pin_rotation',pin),('wrong_pin','project_tls_untrusted','0'*64),('redirect','project_redirect_rejected',pin),('unauthorized','project_http_unauthorized',pin),('limit','project_output_limit',pin),('type','project_protocol_invalid',pin)] if name=='valid' else [('success','project_tls_untrusted',pin)]
            for mode,expected,use_pin in checks:
                Handler.mode=mode;before=Handler.hits
                proxy=f'http://127.0.0.1:{sink.server_port}'
                env={**os.environ,**{key:proxy for key in ['HTTP_PROXY','http_proxy','HTTPS_PROXY','https_proxy','ALL_PROXY','all_proxy']}}
                result=subprocess.run([args.binary,f'https://127.0.0.1:{server.server_port}',expected,use_pin],env=env,capture_output=True,timeout=12)
                if result.returncode:raise AssertionError('transport_'+name+'_'+mode+'_failed: '+result.stderr.decode(errors='replace')[:200])
                if expected=='project_tls_untrusted':
                    assert Handler.hits==before,'rejected_tls_sent_http'
                    counts['rejected_http_requests']+=Handler.hits-before
                else:assert Handler.hits==before+1 and Handler.auth and Handler.body_seen
                counts['tls_checks']+=1
          finally:server.shutdown();server.server_close()
        assert Sink.hits==0,'redirect_or_proxy_reached_sink'
        print(__import__('json').dumps({'status':'passed',**counts,'sink_requests':Sink.hits}))
    finally:sink.shutdown();sink.server_close()


if __name__=='__main__':main()
