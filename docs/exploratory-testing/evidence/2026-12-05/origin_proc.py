#!/usr/bin/env python3
import os
import sys
from pathlib import Path

os.environ.setdefault("ET_SCRATCH", sys.argv[1])
os.environ.setdefault("ET_WT", sys.argv[2])
sys.path.insert(0, sys.argv[1])
import journeys

port = int(sys.argv[3])
server = journeys.OriginServer(("127.0.0.1", port), journeys.State())
print(f"origin-ready {port}", flush=True)
server.serve_forever()
