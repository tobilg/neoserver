"""Measure server process usage separately from the workload generator."""
import json
import resource
import signal
import subprocess
import sys
from pathlib import Path

server = subprocess.Popen(sys.argv[1:])
signal.signal(signal.SIGTERM, lambda *_: server.terminate())
code = server.wait()
usage = resource.getrusage(resource.RUSAGE_CHILDREN)
Path("usage.json").write_text(json.dumps({
    "peak_rss_bytes": usage.ru_maxrss * (1 if sys.platform == "darwin" else 1024),
    "cpu_user_seconds": usage.ru_utime,
    "cpu_system_seconds": usage.ru_stime,
    "exit_code": code,
}, indent=2))
sys.exit(code)
