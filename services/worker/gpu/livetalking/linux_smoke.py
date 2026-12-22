"""No-network synthetic Linux QA for actual CUDA + pinned LiveTalking + eSpeak.

Runs a locally compiled renderer on the machine's real matching NVIDIA GPU.
Prints evidence metadata only (never the media/text); not in cloud image.
"""
from __future__ import annotations

import argparse
import base64
import hashlib
import io
import json
from pathlib import Path
import queue
import subprocess
import sys
import threading
import time

import numpy as np
from PIL import Image

ROOT = Path(__file__).resolve().parent
PHRASES = ('你好，数字人正在进行语音与口型测试。', '蓝色的海面上，今天有三艘小船。')


def verify(renderer, voice, data, pythonpath=None):
    for name in (renderer,voice,data):
        if not Path(name).is_absolute():
            raise ValueError('absolute Linux local dependencies required')
    argv = ['/usr/bin/timeout','--signal=TERM','--kill-after=0.5s','29s',
            sys.executable,'-B','-u',str(ROOT/'engine.py'),
            '--renderer',renderer,'--voice',voice,'--voice-data',data]
    if pythonpath is None:
        argv.insert(5,'-I')  # Before .py; only the selected venv packages are visible.
    proc=subprocess.Popen(argv,stdin=subprocess.PIPE,stdout=subprocess.PIPE,stderr=None,cwd=ROOT)
    seen=queue.Queue(4)
    drain=threading.Event()

    def read_out():
        try:
            while line:=proc.stdout.readline(32769):
                if len(line)>32768:
                    return
                item=json.loads(line)
                while not drain.is_set():
                    try:
                        seen.put(item,timeout=.05)
                        break
                    except queue.Full:
                        continue
        except (ValueError,OSError):
            pass

    reader=threading.Thread(target=read_out,daemon=True)
    reader.start()
    until=time.monotonic()+27

    def recv():
        while time.monotonic()<until:
            try:
                return seen.get(timeout=.1)
            except queue.Empty:
                if proc.poll() is not None:
                    break
        raise ValueError('missing real Linux media response before deadline')

    def send(obj):
        proc.stdin.write(json.dumps(obj,separators=(',',':')).encode('ascii')+b'\n')
        proc.stdin.flush()

    stats=[]
    mouth=[]
    signal=[]
    try:
        proc.stdin.write(b'BOOT\n'); proc.stdin.flush()
        if recv()!={'type':'ready'}:
            raise ValueError('missing live engine readiness')
        for i,t in enumerate(PHRASES,1):
            send({'type':'speak','utterance':i,'text':t})
            images=set(); audio=hashlib.sha256(); count=0
            while True:
                obj=recv()
                if obj.get('type')!='packet' or obj.get('utterance')!=i:
                    raise ValueError('invalid synthetic Linux packet ordering')
                jpeg=base64.b64decode(obj['jpeg'],validate=True)
                pcm=base64.b64decode(obj['pcm'],validate=True)
                if len(pcm)!=3200 or len(jpeg)>20480:
                    raise ValueError('invalid synthetic Linux codec slice')
                img=Image.open(io.BytesIO(jpeg))
                if img.size!=(320,180) or img.format!='JPEG':
                    raise ValueError('invalid synthetic Linux frame format')
                rgb=np.asarray(img)[101:123,146:174]
                x=np.frombuffer(pcm,dtype='<i2').astype(np.float32)/32768
                mouth.append(int(((rgb[:,:,0]<130)&(rgb[:,:,1]<77)).sum()))
                signal.append(float(np.sqrt(np.mean(x*x))))
                images.add(hashlib.sha256(jpeg).hexdigest()); audio.update(pcm); count+=1
                if obj.get('final'):
                    break
            if count<15 or len(images)<15:
                raise ValueError('insufficient advancing real Linux frames')
            stats.append({'frames':count,'unique_jpeg':len(images),'pcm_sha256':audio.hexdigest()})
        corr=float(np.corrcoef(mouth,signal)[0,1])
        if not corr>.75 or stats[0]['pcm_sha256']==stats[1]['pcm_sha256']:
            raise ValueError('Linux speech/visual relationship not established')
        send({'type':'stop','utterance':0}); proc.stdin.close()
        if recv()!={'type':'released'} or proc.wait(timeout=3)!=0:
            raise ValueError('Linux CUDA context teardown unverified')
        return {'local_only':True,'engine':'pinned LiveTalking','speech_visual_r':round(corr,3),
                'utterances':stats,'cuda_context_reset':True}
    finally:
        drain.set()
        if not proc.stdin.closed:
            proc.stdin.close()
        # Do not kill only the timeout parent: it owns every stage's hard stop.
        proc.wait(timeout=31)
        proc.stdout.close()


if __name__=='__main__':
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument('--renderer',required=True)
    p.add_argument('--voice',required=True)
    p.add_argument('--voice-data',required=True)
    p.add_argument('--inherit-local-test-pythonpath',action='store_true',
                   help='Only for conducting no-spend local QA from a hash-checked wheel extraction')
    a=p.parse_args()
    print(json.dumps(verify(a.renderer,a.voice,a.voice_data,a.inherit_local_test_pythonpath or None),sort_keys=True))
