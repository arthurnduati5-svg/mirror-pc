#!/usr/bin/env python3
"""Fail if a change touches a protected file. Usage: git diff --name-only origin/main...HEAD | python3 scripts/guard.py"""
import os, sys
root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
prot = [l.strip() for l in open(os.path.join(root, 'scripts', 'protected.txt')) if l.strip() and not l.startswith('#')]
bad = []
for f in (l.strip() for l in sys.stdin):
    if not f: continue
    if any(f == p or (p.endswith('/') and f.startswith(p)) for p in prot): bad.append(f)
if bad:
    print('Protected files changed. Only the owner may change these:\n  ' + '\n  '.join(bad)); sys.exit(1)
print('No protected files changed.')
