"""Offline QA of a staged Windows pack; launch only with authorized exclusive GPU slot."""
import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import queue
import re
import subprocess
import sys
import threading
import time

from runner import Job


class QA:
    def __init__(self, executable, mode, limit):
        self.job = Job()
        self.deadline = time.monotonic() + limit
        self.items = queue.Queue(2)
        self.reset = None
        self.stage_events = []
        self.process = self.timer = None
        env = {key: os.environ[key] for key in ('SYSTEMROOT', 'WINDIR', 'TEMP', 'TMP') if key in os.environ}
        try:
            self.process = subprocess.Popen([str(executable), mode], cwd=executable.parent,
                                            env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                            stderr=subprocess.PIPE, creationflags=0x4)
            self.job.assign(self.process)
            self.job.resume_primary(self.process)
            self.timer = threading.Timer(limit, self.job.kill)
            self.timer.daemon = True
            self.timer.start()
            self.output = threading.Thread(target=self.read, daemon=True)
            self.stderr = threading.Thread(target=self.read_stderr, daemon=True)
            self.output.start()
            self.stderr.start()
            self.write(b'BOOT\n')
        except BaseException:
            if self.process and self.process.poll() is None:
                self.process.kill()
                self.process.wait(timeout=2)
            self.job.close()
            raise

    def read(self):
        try:
            while True:
                line = self.process.stdout.readline(32769)
                if not line:
                    self.items.put(None, timeout=2)
                    return
                if len(line) > 32768 or not line.endswith(b'\n'):
                    raise ValueError('invalid packet framing')
                self.items.put(json.loads(line), timeout=12)
        except (ValueError, OSError, queue.Full) as exc:
            try:
                self.items.put(exc, timeout=1)
            except queue.Full:
                pass

    def read_stderr(self):
        while line := self.process.stderr.readline(512):
            match = re.fullmatch(rb'CUDA context released; frames=(\d+)\s*', line)
            if match:
                self.reset = int(match[1])
                self.stage_events.append('cuda_reset')
            elif line.startswith(b'CUDA renderer ready:'):
                self.stage_events.append('cuda_ready')
            elif line.startswith(b'GPU failure ('):
                reason = re.search(rb': (cudaError[A-Za-z0-9]+)\s*$', line)
                self.stage_events.append('cuda_api_failed' + (':' + reason[1].decode('ascii') if reason else ''))
            else:
                fixed = re.fullmatch(rb'(?:Local media sidecar failed: |engine stage failed: [A-Za-z_]+ )([A-Za-z_]+)\s*', line)
                if fixed:
                    self.stage_events.append('stage:' + fixed[1].decode('ascii'))

    def write(self, raw):
        self.process.stdin.write(raw)
        self.process.stdin.flush()

    def command(self, typ, generation, text=None):
        obj = {'type': typ, 'utterance': generation}
        if text is not None:
            obj['text'] = text
        self.write(json.dumps(obj).encode() + b'\n')

    def next(self, patience=4):
        item = self.items.get(timeout=max(0.01, min(patience, self.deadline-time.monotonic())))
        if isinstance(item, Exception):
            raise item
        return item

    def finish(self):
        if self.next() is not None or self.process.wait(timeout=3) != 0:
            raise RuntimeError('sidecar did not exit cleanly')
        self.stderr.join(timeout=2)
        deadline = time.monotonic() + .3
        while self.job.active() != 0 and time.monotonic() < deadline:
            time.sleep(.015)
        if self.job.active() != 0 or self.reset is None:
            raise RuntimeError('could not establish context reset and job emptiness')
        self.timer.cancel()
        return self.reset

    def close(self):
        if self.timer:
            self.timer.cancel()
        if self.process:
            try:
                self.job.kill()
                self.process.wait(timeout=2)
                self.stderr.join(timeout=1)
                deadline = time.monotonic() + .75
                while self.job.active() and time.monotonic() < deadline:
                    time.sleep(.015)
                active = self.job.active()
                print(json.dumps({'sidecar_exit': self.process.returncode, 'stage_events': self.stage_events,
                                  'observed_cleanup_active_processes': active}), file=sys.stderr)
                if active:
                    raise RuntimeError('could not confirm Windows Job process cleanup')
            finally:
                for stream in (self.process.stdin, self.process.stdout, self.process.stderr):
                    stream.close()
        self.job.close()


def probe(exe):
    qa = QA(exe, 'probe', 14)
    try:
        if qa.next(12) != {'capability': 'livetalking-cuda-v1', 'available': True}:
            raise RuntimeError('missing real capability attestation')
        return qa.finish()
    finally:
        qa.close()


def sustained(exe):
    qa = QA(exe, 'run', 58)
    turn = 0
    frames = 0
    audio, images = set(), set()
    phrases = ('您好，今天阳光明媚。', '今晚月亮升起来了，我们去公园散步。')
    try:
        if qa.next() != {'type': 'ready'}:
            raise RuntimeError('missing ready')
        start = time.monotonic()
        while frames <= 310:
            turn += 1
            qa.command('speak', turn, phrases[turn % 2])
            checksums = hashlib.sha256()
            while True:
                packet = qa.next()
                if (not isinstance(packet, dict) or packet.get('type') != 'packet'
                        or packet.get('utterance') != turn):
                    raise RuntimeError('generation or media packet mismatch')
                jpg = base64.b64decode(packet['jpeg'], validate=True)
                pcm = base64.b64decode(packet['pcm'], validate=True)
                if len(jpg) > 20480 or not jpg.startswith(b'\xff\xd8') or not jpg.endswith(b'\xff\xd9') or len(pcm) != 3200:
                    raise RuntimeError('bad real media output')
                checksums.update(pcm)
                images.add(hashlib.sha256(jpg).digest())
                frames += 1
                # Model Node's paced output rather than exhausting the pipe instantly.
                remain = start + frames/10 - time.monotonic()
                if remain > 0:
                    time.sleep(remain)
                if packet['final'] is True:
                    break
            audio.add(checksums.digest())
        qa.command('interrupt', turn+1)
        qa.command('stop', 0)
        if qa.next() != {'type': 'released'}:
            raise RuntimeError('missing renderer release marker')
        reset = qa.finish()
        elapsed = time.monotonic() - start
        if elapsed < 30 or len(audio) < 2 or len(images) < 100 or reset < frames:
            raise RuntimeError('insufficient sustained actual CUDA/audio evidence')
        return {'elapsed_seconds': round(elapsed, 2), 'real_pairs': frames,
                'distinct_jpegs': len(images), 'different_pcm': len(audio),
                'cuda_context_reset_frames': reset, 'active_job_processes': 0}
    finally:
        qa.close()


if __name__ == '__main__':
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('executable', type=Path)
    p.add_argument('--probe-only', action='store_true', help='run only the bounded 14-second capability check')
    args = p.parse_args()
    if os.name != 'nt':
        raise SystemExit('native Windows required')
    exe = args.executable.resolve(strict=True)
    if exe.name != 'aetherhub-media.exe':
        raise SystemExit('expected fixed media executable name')
    result = {'probe_cuda_context_reset_frames': probe(exe)}
    if not args.probe_only:
        result['session'] = sustained(exe)
    print(json.dumps(result, indent=2))
