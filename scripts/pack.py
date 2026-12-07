#!/usr/bin/env python3
"""Build the one-paste installer: zip(setup.ps1 + src/*) -> base64 -> stub with SHA-256."""
import base64, hashlib, io, os, subprocess, sys, tempfile, zipfile
root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
out = sys.argv[1] if len(sys.argv) > 1 else os.path.join(root, 'dist')
os.makedirs(out, exist_ok=True)
buf = io.BytesIO()
with zipfile.ZipFile(buf, 'w', zipfile.ZIP_DEFLATED, compresslevel=9) as z:
    z.write(os.path.join(root, 'install', 'setup.ps1'), 'setup.ps1')
    for f in sorted(os.listdir(root)):
        p = os.path.join(root, f)
        if not os.path.isfile(p): continue
        if f.endswith('_test.go') or not (f.endswith('.go') or f in ('go.mod', 'dashboard.html')): continue
        z.write(p, 'src/' + f)
    docs = os.environ.get('MIRROR_DOCS') or (os.path.join(root, 'guides') if os.path.isdir(os.path.join(root, 'guides')) else '/home/claude/mirror-docs')
    if os.path.isdir(docs):
        for f in sorted(os.listdir(docs)):
            if not f.endswith('.md'): continue
            if os.path.getsize(os.path.join(docs, f)) < 300: sys.exit('refusing to pack an empty guide: ' + f)
            z.write(os.path.join(docs, f), 'docs/' + f)
    # ready-made Windows program (amd64): no compiler download or build on the user's PC
    env = dict(os.environ, GOOS='windows', GOARCH='amd64', CGO_ENABLED='0', GOFLAGS='-trimpath')
    tmp = tempfile.mkdtemp()
    for name, flags in (('mirror.exe', '-s -w'), ('mirrord.exe', '-s -w -H=windowsgui')):
        subprocess.check_call(['go', 'build', '-ldflags', flags, '-o', os.path.join(tmp, name), '.'], cwd=root, env=env)
        z.write(os.path.join(tmp, name), 'bin/' + name)
data = buf.getvalue()
open(os.path.join(out, 'mirror-bundle.zip'), 'wb').write(data)
h = hashlib.sha256(data).hexdigest()
tmpl = open(os.path.join(root, 'install', 'stub.ps1.tmpl')).read()
stub = tmpl.replace('@@B64@@', base64.b64encode(data).decode()).replace('@@HASH@@', h)
open(os.path.join(out, 'install-mirror.ps1'), 'w', newline='\n').write(stub)
print('bundle', len(data), 'bytes; paste size', len(stub), 'chars; sha256', h)
