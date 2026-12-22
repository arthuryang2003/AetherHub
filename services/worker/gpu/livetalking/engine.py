"""Pinned LiveTalking avatar/ASR/TTS pipeline with a CUDA and no-recording sink.

Run as a supervised child. Stdin/ stdout are private pipes, not listeners.
"""
from __future__ import annotations

import argparse
import base64
import io
import json
from pathlib import Path
import queue
import re
import struct
import subprocess
import sys
import threading
import time
from types import SimpleNamespace
import wave

ROOT = Path(__file__).resolve().parent
sys.path.insert(0, str(ROOT / 'upstream'))
import numpy as np
import registry
from avatars.base_avatar import BaseAvatar, AudioFrameData
from tts.base_tts import BaseTTS

RATE, WIDTH, HEIGHT, SAMPLES = 16000, 320, 180, 1600
MAX_WAVE, MAX_UTTERANCE_SECONDS = 3 * 1024 * 1024, 12
COLORS = ('background', 'panel', 'halo', 'clothes', 'skin', 'shadow', 'hair',
          'eye', 'lip', 'mouth', 'teeth')


class EngineFault(Exception):
    pass


def local_exe(path):
    path = Path(path).resolve(strict=True)
    if not path.is_file():
        raise EngineFault('missing local executable')
    return str(path)


def palette_bytes():
    p = json.loads((ROOT / 'assets' / 'avatar.json').read_text(encoding='utf-8'))
    colors = p.get('colors', {})
    if p.get('version') != 1 or set(colors) != set(COLORS):
        raise EngineFault('invalid original palette')
    if any(not re.fullmatch(r'#[0-9a-fA-F]{6}', colors[k]) for k in COLORS):
        raise EngineFault('invalid original colors')
    return struct.pack('<11I', *(int(colors[k][1:], 16) for k in COLORS))


def pcm_bytes(audio):
    return (audio * 32767).astype('<i2').tobytes()


def decode_wave(data):
    if not (44 <= len(data) <= MAX_WAVE and data.startswith(b'RIFF') and data[8:12] == b'WAVE'):
        raise EngineFault('invalid offline speech output')
    # Streaming RIFF may advertise an unknown length. wave reads only the bytes
    # actually present, with a fixed bounded allocation here.
    with wave.open(io.BytesIO(data), 'rb') as wav:
        rate = wav.getframerate()
        if wav.getnchannels() != 1 or wav.getsampwidth() != 2 or not 16000 <= rate <= 48000:
            raise EngineFault('unexpected speech sample format')
        raw = wav.readframes(rate * MAX_UTTERANCE_SECONDS + 1)
    if not raw or len(raw) % 2 or len(raw) > 2 * rate * MAX_UTTERANCE_SECONDS:
        raise EngineFault('speech exceeds limit or is empty')
    x = np.frombuffer(raw, dtype='<i2').astype(np.float32)
    if float(np.max(np.abs(x))) < 32:
        raise EngineFault('silent speech result')
    if rate != RATE:
        x = np.interp(np.arange((len(x) * RATE) // rate, dtype=np.float64) * rate / RATE,
                      np.arange(len(x)), x)
    x = np.clip(x / 32767, -1, 1).astype(np.float32)
    return np.pad(x, (0, (-len(x)) % SAMPLES))


def stop_child(proc):
    if proc.poll() is None:
        proc.kill()
    proc.wait(timeout=0.8)


class CUDA:
    def __init__(self, exe, node_session=False):
        argv = [exe] + (['--node-session'] if node_session else [])
        self.proc = subprocess.Popen(argv, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                     stderr=None, shell=False)
        try:
            self.proc.stdin.write(palette_bytes())
            self.proc.stdin.flush()
            if self.proc.stdout.read(1) != b'R':
                raise EngineFault('CUDA did not initialize')
        except BaseException:
            stop_child(self.proc)
            raise

    def frame(self, audio):
        self.proc.stdin.write(pcm_bytes(audio))
        self.proc.stdin.flush()
        raw = self.proc.stdout.read(WIDTH * HEIGHT * 3)
        if len(raw) != WIDTH * HEIGHT * 3:
            raise EngineFault('missing CUDA frame')
        return np.frombuffer(raw, dtype=np.uint8).reshape(HEIGHT, WIDTH, 3)[:, :, ::-1].copy()

    def close(self):
        try:
            self.proc.stdin.close()
            if self.proc.wait(timeout=0.65) != 0:
                raise EngineFault('CUDA exited with an error')
        finally:
            stop_child(self.proc)
            self.proc.stdout.close()


@registry.register('tts', 'aether-offline-cmn')
class OfflineMandarin(BaseTTS):
    def txt_to_audio(self, msg):
        text, metadata = msg
        generation = metadata['utterance']
        parent = self.parent
        if parent.cancelled(generation):
            return
        deadline = time.monotonic() + 3
        if parent.windows_voice:
            args = [parent.voice, 'speak']
            voice_cwd = str(Path(parent.voice).parent)
        else:
            args = [parent.voice, '--stdin', '-b', '1', '-v', 'cmn', '-s', '155', '--stdout']
            if parent.voice_data:
                args.insert(1, '--path=.')
            voice_cwd = parent.voice_data
        proc = subprocess.Popen(args, executable=parent.voice, cwd=voice_cwd,
                                stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                stderr=subprocess.DEVNULL, shell=False)
        results = queue.Queue(maxsize=1)

        def read_bounded():
            try:
                results.put(proc.stdout.read(MAX_WAVE + 1))
            except OSError:
                results.put(None)

        reader = threading.Thread(target=read_bounded, daemon=True)
        reader.start()
        try:
            payload = text.encode('utf-8')
            if not 1 <= len(payload) <= 600 or b'\x00' in payload:
                raise EngineFault('invalid offline speech input')
            proc.stdin.write(payload)
            proc.stdin.close()
            while not parent.cancelled(generation) and time.monotonic() < deadline:
                try:
                    wav = results.get(timeout=0.04)
                    break
                except queue.Empty:
                    pass
            else:
                if parent.cancelled(generation):
                    return
                raise EngineFault('offline Mandarin speech timed out')
            if wav is None or len(wav) > MAX_WAVE:
                raise EngineFault('offline speech output exceeds limit or is unreadable')
            if proc.wait(timeout=max(0, deadline-time.monotonic())) != 0:
                raise EngineFault('offline Mandarin speech failed')
            samples = decode_wave(wav)
            for pos in range(0, len(samples), SAMPLES):
                finish = pos + SAMPLES == len(samples)
                pair = samples[pos:pos+SAMPLES]
                if not parent.enqueue(generation, pair, finish):
                    return
        finally:
            stop_child(proc)
            reader.join(.3)
            if reader.is_alive():
                raise EngineFault('offline voice pipe did not close')
            if proc.stdin and not proc.stdin.closed:
                proc.stdin.close()
            if proc.stdout:
                proc.stdout.close()


def encode_jpeg(frame, windows_media):
    if frame.shape != (HEIGHT, WIDTH, 3) or frame.dtype != np.uint8:
        raise EngineFault('unexpected internal render frame')
    if windows_media:
        # OpenCV is already a pinned LiveTalking dependency. The Windows kit
        # encodes only original BGR pixels; it never reads uploaded images.
        import cv2
        ok, encoded = cv2.imencode('.jpg', frame, [cv2.IMWRITE_JPEG_QUALITY, 78])
        if not ok:
            raise EngineFault('JPEG encoder rejected internal frame')
        return encoded.tobytes()
    from PIL import Image
    buf = io.BytesIO()
    Image.fromarray(frame[:, :, ::-1], 'RGB').save(buf, format='JPEG', quality=78)
    return buf.getvalue()


@registry.register('output', 'aether-paired-stdout')
class Output:
    def __init__(self, parent, **_):
        self.parent, self.video, self.audio = parent, None, []

    def start(self):
        pass

    def stop(self):
        self.video, self.audio = None, []

    def push_video_frame(self, bgr):
        self.video = bgr
        self.audio = []

    def push_audio_frame(self, frame, metadata):
        self.audio.append(frame.astype('<i2', copy=False).tobytes())
        if len(self.audio) != 2 or self.video is None:
            return
        generation = metadata['utterance']
        if self.parent.cancelled(generation):
            return
        jpeg = encode_jpeg(self.video, self.parent.windows_voice)
        pcm = b''.join(self.audio)
        if len(jpeg) > 20480 or len(pcm) != 3200:
            raise EngineFault('mis-sized output slice')
        self.parent.emit({'type':'packet','utterance':generation,
                          'jpeg':base64.b64encode(jpeg).decode('ascii'),
                          'pcm':base64.b64encode(pcm).decode('ascii'),
                          'final':metadata['final']})


@registry.register('avatar', 'aether-original-cuda')
class OriginalAvatar(BaseAvatar):
    def __init__(self, gpu, voice, voice_data, emit, windows_voice=False):
        # Explicit configuration rather than the upstream demo's network TTS,
        # RTMP/WebRTC, recording, or model-specific asset constructors.
        self.opt = SimpleNamespace(fps=10, batch_size=1, sessionid='isolated')
        self.batch_size = 1
        self.gpu, self.voice, self.voice_data, self.emit = gpu, voice, voice_data, emit
        self.windows_voice = windows_voice
        self.custom_index, self.custom_img_cycle = {}, {}
        self.recording, self.speaking = False, False
        self.asr = SimpleNamespace(feat_queue=queue.Queue(1), output_queue=queue.Queue(2))
        self.res_frame_queue = queue.Queue(1)
        self.quit = threading.Event()
        self.failure = threading.Event()
        self.turn = 0
        self.active = False
        self.tts = registry.create('tts', 'aether-offline-cmn', opt=self.opt, parent=self)
        self.output = registry.create('output', 'aether-paired-stdout', parent=self)
        self.threads = []
        self.stage_stop = [self.quit, threading.Event(), threading.Event()]

    def start(self):
        # Run the original pinned LiveTalking TTS queue and both original
        # BaseAvatar orchestration stages; only plugins and transport differ.
        targets = (self.tts.process_tts, self.inference, self.process_frames)
        for target, stop in zip(targets, self.stage_stop):
            t = threading.Thread(target=self.guarded, args=(target, stop), daemon=True)
            t.start()
            self.threads.append(t)

    def guarded(self, target, stop):
        try:
            target(stop)
        except Exception as err:
            print('engine stage failed:', target.__name__, type(err).__name__, file=sys.stderr)
            self.failure.set()
            self.quit.set()

    def cancelled(self, generation):
        return self.quit.is_set() or generation != self.turn or not self.active

    def enqueue(self, generation, audio, final):
        # One writer, one ASR and one inference stage; always enqueue the complete
        # paired audio frames before publishing the feature/display work item.
        while not self.cancelled(generation):
            if self.asr.output_queue.empty() and not self.asr.feat_queue.full():
                meta = {'utterance':generation, 'final':final}
                self.asr.output_queue.put_nowait(AudioFrameData(audio[:800], 0, meta))
                self.asr.output_queue.put_nowait(AudioFrameData(audio[800:], 0, meta))
                self.asr.feat_queue.put_nowait((generation,audio))
                return True
            self.quit.wait(.01)
        return False

    def command(self, typ, generation, text=None):
        if type(generation) is not int or not 0 <= generation <= 2**53 - 1:
            raise EngineFault('invalid local generation')
        if typ == 'stop':
            self.active = False
            self.quit.set()
            return
        if generation <= self.turn:
            return
        self.active = False
        self.turn = generation
        self.tts.flush_talk()
        if typ == 'speak':
            if not isinstance(text, str) or not 1 <= len(text) <= 120 or not text.strip():
                raise EngineFault('invalid local speech text')
            self.active = True
            self.put_msg_txt(text, {'utterance':generation})
        elif typ != 'interrupt':
            raise EngineFault('unexpected local command')

    def inference_batch(self, index, item):
        generation, audio = item
        # Stale work in the original inference pipeline is still de-queued;
        # its original audio metadata ensures the output sink drops it.
        return (self.gpu.frame(audio),)

    def paste_back_frame(self, frame, _):
        return frame

    def record_video_data(self, _):
        pass

    def record_audio_data(self, _):
        pass

    def close(self):
        self.active = False
        self.quit.set()
        # Stop producers first. Allow the original output stage to drain its
        # bounded stale queue while inference observes its own stop flag.
        self.stage_stop[1].set()
        until = time.monotonic() + 1.15
        for t in self.threads[:2]:
            t.join(max(0, until-time.monotonic()))
        self.stage_stop[2].set()
        if len(self.threads) == 3:
            self.threads[2].join(1.1)
        if any(t.is_alive() for t in self.threads):
            # Do not close a CUDA pipe actively read by the inference thread;
            # the process-tree supervisor must take over.
            raise EngineFault('engine stage did not exit cleanly')
        self.gpu.close()


def run(args):
    def emit(obj):
        line = json.dumps(obj, separators=(',', ':'))
        if len(line) > 32767:
            raise EngineFault('in-process media record exceeds bound')
        print(line, flush=True)

    # The parent places this process into a kill-on-close Job Object before
    # granting permission to create CUDA or TTS children.
    if sys.stdin.buffer.readline(16) != b'BOOT\n':
        raise EngineFault('missing supervised boot authorization')
    cmdq = queue.Queue(2)
    def get_in():
        try:
            for line in iter(lambda: sys.stdin.buffer.readline(2049), b''):
                if len(line) > 2048 or not line.endswith(b'\n'):
                    break
                cmdq.put(json.loads(line))
        except (ValueError, OSError):
            pass
        cmdq.put(None)
    threading.Thread(target=get_in, daemon=True).start()
    voice, renderer = local_exe(args.voice), local_exe(args.renderer)
    data = str(Path(args.voice_data).resolve(strict=True)) if args.voice_data else None
    if data and not (Path(data) / 'espeak-ng-data' / 'cmn_dict').is_file():
        raise EngineFault('Mandarin data missing from selected package')
    gpu = CUDA(renderer)
    avatar = registry.create('avatar', 'aether-original-cuda', gpu=gpu, voice=voice, voice_data=data, emit=emit)
    try:
        avatar.start()
        emit({'type':'ready'})
        while not avatar.quit.is_set():
            try:
                msg = cmdq.get(timeout=.05)
            except queue.Empty:
                continue
            if msg is None:
                break
            avatar.command(msg['type'], msg['utterance'], msg.get('text'))
    finally:
        avatar.close()
    if avatar.failure.is_set():
        raise EngineFault('orchestration stage failed')
    emit({'type':'released'})


if __name__ == '__main__':
    p = argparse.ArgumentParser()
    p.add_argument('--voice', required=True)
    p.add_argument('--voice-data')
    p.add_argument('--renderer', required=True)
    try:
        run(p.parse_args())
    except Exception as exc:
        print('engine process failed:', type(exc).__name__, str(exc) if isinstance(exc, EngineFault) else '', file=sys.stderr)
        raise SystemExit(2)
