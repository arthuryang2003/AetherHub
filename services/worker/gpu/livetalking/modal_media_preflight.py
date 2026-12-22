"""Offline, non-allocating Linux T4 media evidence/price illustration.

No Modal import, application/registry write, provider API, spend or override.
It is deliberately impossible for this utility to admit or launch a lease.
"""
import hashlib
import json
from decimal import Decimal
from pathlib import Path

ROOT = Path(__file__).resolve().parent
FILES = ('Dockerfile.modal-t4','Dockerfile.modal-t4.dockerignore','modal-t4.wheels.txt',
         'linux-entrypoint.sh','espeak-offline-deps.patch','engine.py','avatar.cu','assets/avatar.json','upstream/LICENSE',
         'upstream/registry.py','upstream/avatars/base_avatar.py','upstream/tts/base_tts.py',
         'upstream/utils/image.py','upstream/utils/logger.py')


def study():
    d=Decimal
    protective_secs=d(90)
    # Conservative quote scenario, not a grant. 2 physical cores, 2 GiB,
    # multipliers n× for both T4 and CPU/RAM according to the case below.
    t4=d('.000150'); standard_cpu=d('.0000131'); standard_ram=d('.00000222')
    compute=protective_secs*(t4+3*(2*standard_cpu+2*standard_ram))
    # Adversarial planning values only; no claim these bound actual FX or tax.
    planning_cny=compute*d('9')*d('1.30')
    return {'mode':'offline-only','admitted':False,'allocations':0,'launch_enabled':False,
            'target':'linux/amd64; NVIDIA T4; native sm_75; no fallback',
            'input_mode':'fixed private stdio control, network off, no provider credentials',
            'startup_target_seconds':45,'local_process_term_seconds':29,
            'local_process_kill_seconds':'29.5','requested_provider_exec_max_seconds':30,
            'protective_sandbox_lifetime_seconds':int(protective_secs),
            'requested_physical_cpu_hard_max':2,'requested_memory_mib_hard_max':2048,
            'published_compute_illustration_usd':str(compute),
            'illustrative_compute_cny_with_9_fx_and_30pct_markup':str(planning_cny),
            'all_in_cny_limit':'20.00','verified_all_in_quote':None,
            'required_before_any_create':[
                'independently reviewed immutable Linux OCI digest, no remote build/registry expense',
                'supplier hard CPU/RAM ceilings and 30-second full remote process-tree bound',
                'one-create semantics with recoverable identity (including SDK retry review)',
                'workspace/account-specific all-in hard CNY limit including setup, billing close, fees and taxes',
                'independent same-ID stopped status and final usage/billing report source',
                'approved privacy boundaries for synthetic-only provider stdio and no secret injection',
                'approved broker path and fresh coordinator authorization'],
            'source_sha256':{f:hashlib.sha256((ROOT/f).read_bytes()).hexdigest() for f in FILES}}


if __name__=='__main__':
    print(json.dumps(study(),indent=2,ensure_ascii=True,sort_keys=True))
    raise SystemExit(2)
