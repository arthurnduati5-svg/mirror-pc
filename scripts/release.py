#!/usr/bin/env python3
"""Sign a built bundle for Mirror's daily self-update and print the files to attach to a GitHub release.

  python3 scripts/release.py --gen KEYFILE        make a new update key (keep KEYFILE private; it is the only way to ship updates)
  python3 scripts/release.py KEYFILE [BUNDLE]     sign dist/mirror-bundle.zip -> dist/mirror-bundle.zip.sig

The public key (printed) is what you paste into the dashboard: Settings, Updates, Update key.
"""
import hashlib, os, sys
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
from cryptography.hazmat.primitives import serialization

def pub_hex(priv):
    return priv.public_key().public_bytes(serialization.Encoding.Raw, serialization.PublicFormat.Raw).hex()

if len(sys.argv) >= 3 and sys.argv[1] == '--gen':
    path = sys.argv[2]
    if os.path.exists(path): sys.exit('refusing to overwrite ' + path)
    k = Ed25519PrivateKey.generate()
    raw = k.private_bytes(serialization.Encoding.Raw, serialization.PrivateFormat.Raw, serialization.NoEncryption())
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    os.write(fd, raw.hex().encode()); os.close(fd)
    print('update key (public, paste into the dashboard):', pub_hex(k)); sys.exit(0)
if len(sys.argv) < 2: sys.exit(__doc__)
root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
bundle = sys.argv[2] if len(sys.argv) > 2 else os.path.join(root, 'dist', 'mirror-bundle.zip')
k = Ed25519PrivateKey.from_private_bytes(bytes.fromhex(open(sys.argv[1]).read().strip()))
data = open(bundle, 'rb').read()
sig = k.sign(hashlib.sha256(data).digest()).hex()
open(bundle + '.sig', 'w').write(sig)
print('signed', bundle, 'with key', pub_hex(k)); print('attach to the release: ', bundle, bundle + '.sig')
