#!/usr/bin/env python3
"""Build/test the native exporter and a synthetic-only sandbox fixture app.

Creates a new output directory; never launches the app or uses a signing identity.
"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import plistlib
import subprocess
import sys


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--mode', choices=['fixture', 'client'], default='fixture')
    parser.add_argument('--output', required=True, type=Path, help='New absent private output directory')
    args = parser.parse_args()
    if sys.platform != 'darwin':
        raise SystemExit('macos_required')
    parent = args.output.parent.resolve(strict=True)
    output = parent / args.output.name
    output.mkdir(mode=0o700)  # Exclusive: no overwrite or reuse of an existing bundle.
    source = Path(__file__).resolve().parent
    test = output / 'exporter-tests'
    common = ['xcrun', 'clang', '-fobjc-arc', '-fno-modules', '-Wall', '-Wextra', '-Werror']
    subprocess.run(common + ['-framework', 'Foundation', str(source/'Sources/APExporter.m'), str(source/'Tests/exporter_test.m'), '-o', str(test)], check=True)
    subprocess.run([str(test)], check=True, timeout=20)
    native = [str(source/'Sources/APExporter.m'), str(source/'Sources/APClientProtocol.m'), str(source/'Sources/APClientIO.m'), str(source/'Sources/APCompanionClient.m')]
    for name in ['client_protocol', 'client_io', 'client_state']:
        target = output/(name+'-tests')
        subprocess.run(common + ['-Wno-unused-parameter','-framework','Foundation','-framework','Security'] + native + [str(source/('Tests/'+name+'_test.m')), '-o',str(target)],check=True)
        subprocess.run([str(target)],check=True,timeout=20)

    golden = json.loads((source/'Tests/selection-golden.json').read_text())
    preimage = json.dumps(json.loads(golden['preimage_utf8']), sort_keys=True, separators=(',', ':'), ensure_ascii=False)
    if preimage != golden['preimage_utf8'] or hashlib.sha256(preimage.encode()).hexdigest() != golden['sha256']:
        raise SystemExit('selection_golden_mismatch')
    fixtures = output/'Fixtures'
    selected = fixtures/'Selected'
    (selected/'src').mkdir(mode=0o700, parents=True)
    bodies = {'README.md': b'Synthetic selected project\n', 'src/main.go': b'package fixture\n\n// Explicitly selected synthetic source.\n'}
    hashes = {}
    for path, body in bodies.items():
        target = selected/path
        target.write_bytes(body)
        target.chmod(0o600)
        hashes[path] = hashlib.sha256(body).hexdigest()
    (fixtures/'sibling.txt').write_text('Out-of-scope synthetic sibling\n')
    (fixtures/'sibling.txt').chmod(0o600)
    (selected/'linked.txt').symlink_to('../sibling.txt')
    os.mkfifo(selected/'pipe.txt', mode=0o600)
    app = output/('Atrium Project Companion.app' if args.mode == 'client' else 'Atrium Project Fixture.app')
    contents = app/'Contents'
    (contents/'MacOS').mkdir(parents=True)
    (contents/'Resources').mkdir()
    # Stable fixture ID, explicitly not a production identity or upgrade guarantee.
    info = {'CFBundleIdentifier':'com.atrium.project-companion.fixture', 'CFBundleExecutable':'AtriumProjectFixture', 'CFBundleName':'Atrium Project Fixture', 'CFBundleDisplayName':'Atrium Project Fixture', 'CFBundlePackageType':'APPL', 'CFBundleVersion':'1', 'CFBundleShortVersionString':'0.1.0', 'NSHighResolutionCapable':True, 'LSMinimumSystemVersion':'12.0'}
    if args.mode == 'client':
        info.update(CFBundleIdentifier='com.atrium.project-companion',CFBundleExecutable='AtriumProjectCompanion',CFBundleName='Atrium Project Companion',CFBundleDisplayName='Atrium Project Companion',NSAppTransportSecurity={'NSAllowsLocalNetworking':True})
    (contents/'Info.plist').write_bytes(plistlib.dumps(info))
    manifest = {'schema':1,'fixture_directory':str(selected),'paths':sorted(bodies),'expected_sha256':hashes}
    (contents/'Resources/fixture.json').write_text(json.dumps(manifest, sort_keys=True))
    binary = contents/'MacOS'/info['CFBundleExecutable']
    app_sources = native + [str(source/'Sources/client_main.m')] if args.mode == 'client' else [str(source/'Sources/APExporter.m'),str(source/'Sources/main.m')]
    subprocess.run(common + ['-Wno-unused-parameter','-framework','Foundation','-framework','AppKit','-framework','Security'] + app_sources + ['-o',str(binary)], check=True)
    entitlements = source/('ProjectCompanionClient.entitlements' if args.mode == 'client' else 'ProjectCompanion.entitlements')
    subprocess.run(['codesign','--force','--sign','-','--entitlements',str(entitlements),str(app)],check=True)
    subprocess.run(['codesign','--verify','--strict','--verbose=2',str(app)],check=True)
    receipt = {'schema':1,'mode':('dedicated_loopback_client_ad_hoc' if args.mode == 'client' else 'synthetic_only_ad_hoc'),'app':str(app),'selected_fixture':str(selected),'binary_sha256':hashlib.sha256(binary.read_bytes()).hexdigest(),'exporter_sha256':hashlib.sha256((source/'Sources/APExporter.m').read_bytes()).hexdigest(),'entitlements_sha256':hashlib.sha256(entitlements.read_bytes()).hexdigest(),'unit_tests':'passed','launch_performed':False,'os_scope_validation':'pending'}
    path = output/'build-receipt.json'
    path.write_text(json.dumps(receipt,indent=2)+'\n')
    path.chmod(0o600)
    print(json.dumps(receipt))


if __name__ == '__main__':
    main()
