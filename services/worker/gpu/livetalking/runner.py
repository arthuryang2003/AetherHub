"""Operator-started single local LiveTalking lease. No cloud dispatch or retries."""
from __future__ import annotations

import argparse
import ctypes
from ctypes import wintypes as w
from datetime import datetime, timezone
import http.client
import json
import os
from pathlib import Path
import queue
import re
import ssl
import subprocess
import sys
import threading
import time
from urllib.parse import urlsplit

PROD = 'https://43.142.18.248:18443'
ROUTE = '/api/live-trial/worker/'
BASE = Path(__file__).resolve().parent
CRED = re.compile(r'[A-Za-z0-9_-]{32,128}\Z', flags=re.ASCII)
ID = re.compile(r'trial_[a-f0-9]{48}\Z', flags=re.ASCII)
LEASE = re.compile(r'livelease_[a-f0-9]{48}\Z', flags=re.ASCII)
UTC_NANO = re.compile(r'([0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2})(?:\.([0-9]{1,9}))?(?:Z|\+00:00)\Z', flags=re.ASCII)


class Fault(Exception):
    pass


class Limit(ctypes.Structure):
    _fields_ = [('per_process',ctypes.c_longlong),('per_job',ctypes.c_longlong),
                ('flags',w.DWORD),('min_working',ctypes.c_size_t),('max_working',ctypes.c_size_t),
                ('active_limit',w.DWORD),('affinity',ctypes.c_size_t),('priority',w.DWORD),
                ('schedule',w.DWORD)]


class Counters(ctypes.Structure):
    _fields_ = [(name, ctypes.c_ulonglong) for name in ('read','write','other','rb','wb','ob')]


class Extended(ctypes.Structure):
    _fields_ = [('basic', Limit), ('io', Counters), ('proc_mem', ctypes.c_size_t),
                ('job_mem', ctypes.c_size_t), ('peak_proc', ctypes.c_size_t), ('peak_job', ctypes.c_size_t)]


class Accounting(ctypes.Structure):
    _fields_ = [(n,ctypes.c_longlong) for n in ('u','k','up','kp')] + [
        (n,w.DWORD) for n in ('page_faults','total','active','terminated')]


class ThreadEntry(ctypes.Structure):
    _fields_ = [('size',w.DWORD),('usage',w.DWORD),('thread',w.DWORD),('owner',w.DWORD),
                ('base',w.LONG),('delta',w.LONG),('flags',w.DWORD)]


class Job:
    """Windows OS process-tree boundary inherited by CUDA and TTS subprocesses."""
    def __init__(self):
        if os.name != 'nt':
            raise Fault('this packaged local worker requires Windows Job Object support')
        k = ctypes.WinDLL('kernel32', use_last_error=True)
        for name, ret, args in (
            ('CreateJobObjectW',w.HANDLE,[ctypes.c_void_p,w.LPCWSTR]),
            ('SetInformationJobObject',w.BOOL,[w.HANDLE,ctypes.c_int,ctypes.c_void_p,w.DWORD]),
            ('QueryInformationJobObject',w.BOOL,[w.HANDLE,ctypes.c_int,ctypes.c_void_p,w.DWORD,ctypes.c_void_p]),
            ('AssignProcessToJobObject',w.BOOL,[w.HANDLE,w.HANDLE]),
            ('TerminateJobObject',w.BOOL,[w.HANDLE,w.UINT]),
            ('CloseHandle',w.BOOL,[w.HANDLE]),
            ('CreateToolhelp32Snapshot',w.HANDLE,[w.DWORD,w.DWORD]),
            ('Thread32First',w.BOOL,[w.HANDLE,ctypes.POINTER(ThreadEntry)]),
            ('Thread32Next',w.BOOL,[w.HANDLE,ctypes.POINTER(ThreadEntry)]),
            ('OpenThread',w.HANDLE,[w.DWORD,w.BOOL,w.DWORD]),
            ('ResumeThread',w.DWORD,[w.HANDLE]),
        ):
            fn=getattr(k,name); fn.argtypes=args; fn.restype=ret
        self.api, self.handle = k, k.CreateJobObjectW(None,None)
        self.lock = threading.Lock()
        if not self.handle:
            raise Fault('cannot create local process boundary')
        x = Extended(); x.basic.flags = 0x2000
        if not k.SetInformationJobObject(self.handle,9,ctypes.byref(x),ctypes.sizeof(x)):
            self.close()
            raise Fault('cannot configure local process boundary')

    def assign(self, proc):
        if not self.api.AssignProcessToJobObject(self.handle, int(proc._handle)):
            raise Fault('engine cannot enter Windows Job Object')

    def resume_primary(self, proc):
        # Python's Windows venv launcher may create an interpreter process
        # immediately. Never start it until assigned to the process boundary.
        k=self.api
        snapshot=k.CreateToolhelp32Snapshot(0x4,0)
        if not snapshot or snapshot==ctypes.c_void_p(-1).value:
            raise Fault('cannot enumerate suspended local engine thread')
        try:
            entry=ThreadEntry(); entry.size=ctypes.sizeof(entry)
            found=k.Thread32First(snapshot,ctypes.byref(entry))
            ids=[]
            while found:
                if entry.owner==proc.pid:
                    ids.append(entry.thread)
                entry.size=ctypes.sizeof(entry)
                found=k.Thread32Next(snapshot,ctypes.byref(entry))
            if len(ids)!=1:
                raise Fault('could not identify suspended local engine thread')
            handle=k.OpenThread(0x2,False,ids[0])
            if not handle:
                raise Fault('cannot open suspended local engine thread')
            try:
                if k.ResumeThread(handle)!=1:
                    raise Fault('cannot resume isolated engine thread')
            finally:
                k.CloseHandle(handle)
        finally:
            k.CloseHandle(snapshot)

    def active(self):
        with self.lock:
            if not self.handle:
                raise Fault('process boundary closed before accounting')
            a = Accounting()
            if not self.api.QueryInformationJobObject(self.handle,1,ctypes.byref(a),ctypes.sizeof(a),None):
                raise Fault('cannot measure local process release')
            return a.active

    def kill(self):
        with self.lock:
            if self.handle and not self.api.TerminateJobObject(self.handle, 1):
                # Closing the last handle triggers kill-on-close; do not report
                # release if an active-process measurement is no longer possible.
                self.api.CloseHandle(self.handle)
                self.handle = None

    def close(self):
        with self.lock:
            if self.handle:
                self.api.CloseHandle(self.handle)
                self.handle = None


def absolute_file(path):
    p = Path(path)
    if not p.is_absolute() or not p.is_file():
        raise Fault('an existing absolute local file path is required')
    return str(p.resolve())


class Engine:
    def __init__(self, args, job):
        self.job = job
        self.inbox = queue.Queue(3)
        self.ignore_media = threading.Event()
        self.proc = None
        self.timer = None
        self.watchdog_fired = threading.Event()
        self.released_marker = False
        self.release_mode = None
        argv = [sys.executable, '-u', '-B', str(BASE/'engine.py'),
                '--renderer', absolute_file(args.renderer), '--voice', absolute_file(args.voice)]
        if args.voice_data:
            p=Path(args.voice_data)
            if not p.is_absolute() or not (p/'espeak-ng-data'/'cmn_dict').is_file():
                raise Fault('selected local voice directory lacks verified Mandarin data')
            argv += ['--voice-data', str(p.resolve())]
        # No provider credentials or input files are inherited by media processes.
        keys = ('SYSTEMROOT','WINDIR','COMSPEC','PATH','PATHEXT','TEMP','TMP',
                'USERPROFILE','HOMEDRIVE','HOMEPATH','LOCALAPPDATA','APPDATA','PROGRAMDATA')
        env = {k:os.environ[k] for k in keys if k in os.environ}
        self.proc = subprocess.Popen(argv, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                     stderr=None, shell=False, env=env, cwd=BASE,
                                     creationflags=0x4)  # CREATE_SUSPENDED
        try:
            self.job.assign(self.proc)
            self.job.resume_primary(self.proc)
            self.proc.stdin.write(b'BOOT\n'); self.proc.stdin.flush()
            self.read_thread=threading.Thread(target=self.reader, name='paired-media', daemon=True)
            self.read_thread.start()
        except BaseException:
            if self.proc.poll() is None:
                self.proc.kill()
            self.proc.wait(timeout=1)
            raise

    def reader(self):
        try:
            while True:
                line = self.proc.stdout.readline(32769)
                if not line:
                    return
                if len(line)>32768 or not line.endswith(b'\n'):
                    return
                item=json.loads(line)
                if item.get('type')=='released':
                    self.released_marker=True
                    continue
                while not self.ignore_media.is_set():
                    try:
                        self.inbox.put(item,timeout=.03)
                        break
                    except queue.Full:
                        continue
        except (OSError,ValueError,AttributeError):
            return

    def command(self, typ, utterance, text=None):
        item={'type':typ,'utterance':utterance}
        if text is not None:
            item['text']=text
        self.proc.stdin.write(json.dumps(item, separators=(',',':')).encode('ascii')+b'\n')
        self.proc.stdin.flush()

    def mark_deadline(self, until):
        if self.timer:
            self.timer.cancel()
        def fire():
            self.watchdog_fired.set()
            self.job.kill()
        self.timer = threading.Timer(max(0,until-time.monotonic()),fire)
        self.timer.daemon = True
        self.timer.start()

    def next(self, patience):
        try:
            return self.inbox.get(timeout=patience)
        except queue.Empty:
            if self.proc.poll() is not None:
                raise Fault('media engine exited unexpectedly')
            return None

    def await_ready(self, until):
        while time.monotonic() < until:
            if self.next(.05) == {'type':'ready'}:
                return
        raise Fault('media engine startup deadline exceeded')

    def close(self, graceful_seconds):
        self.ignore_media.set()
        try:
            if self.proc.poll() is None:
                try:
                    self.command('stop', 0)
                    self.proc.stdin.close()
                    self.proc.wait(timeout=max(0, graceful_seconds))
                except (OSError, subprocess.TimeoutExpired):
                    pass
            if self.proc.poll() is not None:
                self.read_thread.join(.15)
            if self.proc.poll() is None or self.job.active() != 0:
                self.job.kill()
                self.release_mode = 'local_os_terminated'
            elif self.released_marker and self.proc.returncode == 0 and not self.watchdog_fired.is_set():
                self.release_mode = 'cuda_context_reset'
            else:
                # A pre-readiness failure or deadline may leave no process,
                # without proof of the graceful CUDA reset code path.
                self.release_mode = 'local_os_terminated'
            until=time.monotonic()+.8
            while self.job.active() != 0 and time.monotonic()<until:
                time.sleep(.015)
            released=self.job.active()==0 and self.proc.wait(timeout=.2) is not None
            if released:
                print('local GPU release:',self.release_mode,'job_active=0',file=sys.stderr)
            return released
        except (Fault, OSError, subprocess.SubprocessError):
            return False
        finally:
            if self.timer:
                self.timer.cancel()
            self.job.close()


class Client:
    def __init__(self, args):
        if args.mode == 'qa-once':
            self.origin = args.origin
            if not re.fullmatch(r'https://127\.0\.0\.1:[1-9][0-9]{3,4}', self.origin):
                raise Fault('QA requires exact HTTPS loopback and a fixture CA')
            self.context = ssl.create_default_context(cafile=absolute_file(args.ca))
        else:
            self.origin = PROD
            self.context = ssl.create_default_context()
        self.context.minimum_version = ssl.TLSVersion.TLSv1_2
        u = urlsplit(self.origin)
        try:
            self.host, self.port = u.hostname, u.port
        except ValueError:
            raise Fault('invalid HTTPS port') from None
        p = absolute_file(args.token_file)
        with open(p, 'rb') as f:
            token=f.read(256).decode('ascii').strip()
        if not CRED.fullmatch(token) or token.startswith(('ab_','livelease_')):
            raise Fault('invalid dedicated worker token file')
        self.token=token
        self.run_id=self.lease=None

    def request(self, action, data=None):
        if action == 'claim':
            if self.run_id or self.lease:
                raise Fault('claim already consumed')
            path=ROUTE+'claim'
        else:
            if action not in ('command','ready','chunk','end','receipt') or not self.run_id or not self.lease:
                raise Fault('invalid scoped worker command')
            path=ROUTE+self.run_id+'/'+action
        headers={'Accept':'application/json','Authorization':'Bearer '+self.token}
        if self.lease:
            headers['Live-Lease']=self.lease
        method='GET' if data is None else 'POST'
        body=None
        if data is not None:
            headers.update({'Origin':self.origin,'Content-Type':'application/json'})
            body=json.dumps(data,separators=(',',':')).encode('ascii')
            if len(body)>32768:
                raise Fault('worker request exceeds budget')
        c=http.client.HTTPSConnection(self.host,self.port,context=self.context,timeout=.9)
        try:
            c.request(method,path,body,headers)
            r=c.getresponse()
            raw=r.read(4097)
            if len(raw)>4096 or 300<=r.status<400:
                raise Fault('unexpected worker response')
            obj=json.loads(raw) if raw else {}
            if not isinstance(obj,dict):
                raise Fault('unexpected worker response shape')
            return r.status,obj
        except (OSError,http.client.HTTPException,ValueError):
            # Any ambiguous POST stops locally; no retries or failover.
            raise Fault('worker HTTPS request failed without replay') from None
        finally:
            c.close()


def utc_deadline(raw, maximum, now=None):
    m=UTC_NANO.fullmatch(raw) if isinstance(raw,str) and len(raw)<=40 else None
    if not m:
        raise Fault('invalid UTC server deadline')
    # Go uses RFC3339Nano. Python 3.9 accepts six fractional digits; truncate
    # toward the earlier deadline and never extend the local monotonic bound.
    whole,fraction=m.groups()
    try:
        utc=datetime.fromisoformat(whole+'.'+(fraction or '').ljust(6,'0')[:6]+'+00:00')
    except ValueError:
        raise Fault('invalid UTC server deadline') from None
    left=(utc - datetime.now(timezone.utc)).total_seconds()
    if not 0<left<=maximum+2:
        raise Fault('server deadline is outside local window')
    return min(now+maximum if now is not None else float('inf'),time.monotonic()+left)


def claim(c):
    status, obj = c.request('claim',{})
    if status==204:
        return None
    if status!=200 or obj.get('provider')!='local-workstation' or obj.get('execution_timeout_seconds')!=30:
        raise Fault('no authorized local workstation lease')
    if not isinstance(obj.get('run_id'),str) or not ID.fullmatch(obj['run_id']):
        raise Fault('invalid lease run ID')
    if not isinstance(obj.get('lease_token'),str) or not LEASE.fullmatch(obj['lease_token']):
        raise Fault('invalid scoped lease token')
    c.run_id,c.lease=obj['run_id'],obj['lease_token']
    return utc_deadline(obj.get('startup_deadline'),45,time.monotonic())


def packet(event, seq):
    if event.get('type')!='packet' or not isinstance(event.get('jpeg'),str) or not isinstance(event.get('pcm'),str):
        raise Fault('malformed local media packet')
    return {'utterance':event['utterance'],'seq':seq,'jpeg':event['jpeg'],
            'pcm':event['pcm'],'sample_rate':16000}


def run_loop(c,e,until):
    generation=0
    seq=0
    total=0
    next_slice=0.
    active=False
    while time.monotonic()<until and not e.watchdog_fired.is_set():
        status, cmd=c.request('command')
        if status!=200:
            raise Fault('worker command refused')
        kind, turn=cmd.get('type'),cmd.get('utterance')
        if type(turn) is not int or not generation<=turn<=10000:
            raise Fault('worker command generation regressed')
        if kind=='stop':
            return
        if kind not in ('idle','interrupt','speak'):
            raise Fault('unknown worker command')
        if turn>generation:
            generation=turn
            seq=0
            active=kind=='speak'
            text=cmd.get('text') if active else None
            if active and (not isinstance(text,str) or not 1<=len(text)<=120 or not text.strip()):
                raise Fault('invalid speech command')
            e.command('speak' if active else 'interrupt', generation,text)
            next_slice=0.
        now=time.monotonic()
        if now<next_slice or now>=until:
            time.sleep(min(.03,max(0,until-now)))
            continue
        event=e.next(.03)
        if not event or not active or event.get('utterance')!=generation:
            continue
        if total>=300 or time.monotonic()>=until:
            return
        status, response=c.request('chunk',packet(event,seq+1))
        if status==410:
            return
        if status==409 and response.get('error',{}).get('code')=='trial_generation_stale':
            active=False
            continue
        if status!=204:
            raise Fault(f'worker media rejected ({status})')
        seq+=1; total+=1; next_slice=now+.1
        if event.get('final'):
            status, response=c.request('end',{'utterance':generation})
            if status==410:
                return
            if (status!=204 and not (status==409 and
                    response.get('error',{}).get('code')=='trial_generation_stale')):
                raise Fault(f'worker media end rejected ({status})')
            active=False


def once(args):
    c=Client(args)
    job=Job()
    e=None
    released=False
    lease=None
    hard_until=time.monotonic()+45
    try:
        # Validate all immutable entrypoint file paths before claiming.
        absolute_file(args.voice); absolute_file(args.renderer)
        if args.voice_data and not (Path(args.voice_data)/'espeak-ng-data'/'cmn_dict').is_file():
            raise Fault('Mandarin voice pack unavailable')
        lease=claim(c)
        if lease is None:
            return
        hard_until=lease
        e=Engine(args,job)
        e.mark_deadline(lease)
        e.await_ready(lease-1)
        # The workstation clock starts before READY request; a slow/lost reply
        # cannot extend either Core's deadline or the local hard watchdog.
        started=time.monotonic()
        hard_until=min(lease,started+30)
        e.mark_deadline(hard_until)
        s,obj=c.request('ready',{})
        if s!=200 or obj.get('run_id')!=c.run_id or obj.get('status')!='RUNNING':
            raise Fault('Core refused readiness')
        hard_until=utc_deadline(obj.get('execution_deadline'),30,started)
        e.mark_deadline(hard_until)
        run_loop(c,e,hard_until-2.6)
    finally:
        if e is None:
            try:
                released=job.active()==0
            finally:
                job.close()
        else:
            released=e.close(min(2.4, max(0,hard_until-time.monotonic())))
        if c.run_id is not None:
            report = {'outcome':'released' if released else 'uncertain'}
            if released:
                report['released_at']=datetime.now(timezone.utc).isoformat(timespec='milliseconds').replace('+00:00','Z')
            status,_=c.request('receipt',report)
            if status!=200 or not released:
                raise Fault('local release must be reconciled; never redispatch automatically')


def diagnostic(args):
    job=Job()
    e=None
    until=time.monotonic()+30
    try:
        e=Engine(args,job)
        e.mark_deadline(until)
        e.await_ready(until-2.6)
        for turn,text in enumerate(('你好，数字人正在进行语音与口型测试。','蓝色的海面上，今天有三艘小船。'),1):
            e.command('speak',turn,text)
            seq=0
            print(json.dumps({'type':'reset','utterance':turn}),flush=True)
            while time.monotonic()<until-2.6:
                event=e.next(.1)
                if not event or event.get('utterance')!=turn:
                    continue
                seq+=1
                print(json.dumps({'type':'media',**packet(event,seq)},separators=(',',':')),flush=True)
                if event.get('final'):
                    print(json.dumps({'type':'end','utterance':turn}),flush=True)
                    break
            else:
                raise Fault('local synthetic speech did not finish')
    finally:
        if e is None:
            job.close()
        elif not e.close(min(2.4,max(0,until-time.monotonic()))):
            raise Fault('local test release uncertain')


def main():
    p=argparse.ArgumentParser(description=__doc__)
    modes=p.add_subparsers(dest='mode',required=True)
    for mode in ('diagnostic','qa-once','workstation-once'):
        sub=modes.add_parser(mode)
        sub.add_argument('--renderer',required=True)
        sub.add_argument('--voice',required=True)
        sub.add_argument('--voice-data')
        if mode!='diagnostic':
            sub.add_argument('--token-file',required=True)
        if mode=='qa-once':
            sub.add_argument('--origin',required=True)
            sub.add_argument('--ca',required=True)
    args=p.parse_args()
    try:
        diagnostic(args) if args.mode=='diagnostic' else once(args)
    except (Fault,OSError,ValueError,subprocess.SubprocessError) as ex:
        print('live worker stopped:', str(ex) if isinstance(ex,Fault) else type(ex).__name__,file=sys.stderr)
        return 2
    return 0


if __name__=='__main__':
    raise SystemExit(main())
