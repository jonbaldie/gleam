import collections
import re
import statistics
import subprocess
import sys
import time
import pathlib

def docker(*args):
    return subprocess.check_output(['docker', *args], text=True).strip()

reps, batch, *tags = sys.argv[1:]
times = collections.defaultdict(list)
images = {t: docker('image', 'inspect', '-f', '{{.Id}}', t) for t in tags}
sizes = {t: int(docker('image', 'inspect', '-f', '{{.Size}}', t)) for t in tags}
print('batch\trun\timage\tseconds\tbytes\tpackages\tconsumer\tlint\terrors', flush=True)
errors = 0
for i in range(int(reps)):
    for tag in tags:
        start = time.monotonic()
        p = subprocess.run(['docker','run','--rm',images[tag]], stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, timeout=180)
        elapsed = round(time.monotonic()-start, 3)
        log = p.stdout
        pathlib.Path(f'{batch}-{i+1}-{tag.split(":")[-1]}.log').write_text(log)
        pkgs = set(re.findall(r'^ok\s+github.com/jonbaldie/gleam(\S*)\s', log, re.M))
        lint = log.count('0 issues.')
        consumer = log.count('external consumer: two responses, one origin call')
        err = int(p.returncode != 0 or pkgs != {'','/cache','/proxy','/cachepolicy'} or lint != 1 or consumer != 1 or '(cached)' in log)
        print(batch,i+1,tag,elapsed,sizes[tag],len(pkgs),consumer,lint,err,sep='\t',flush=True)
        errors += err
        if err:
            print(log, file=sys.stderr)
            sys.exit(1)
        times[tag].append(elapsed)
for tag, runs in times.items():
    print(f'{tag} median={statistics.median(runs):.3f}s range={min(runs)}..{max(runs)}s runs={len(runs)} packages={4*len(runs)} errors={errors}', file=sys.stderr)
