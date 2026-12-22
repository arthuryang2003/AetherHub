"""Fixed Node GPU sidecar: bounded private pipes, no credentials or network."""
from __future__ import annotations

import base64
import json
import os
from pathlib import Path
import queue
import sys
import threading
import time
import unicodedata


CAPABILITY = 'livetalking-cuda-v1'
MAX_COMMAND = 4096
MAX_OUTPUT = 32768
MAX_GENERATION = (1 << 53) - 1
PROBE_TEXT = '您好，今天阳光明媚。'


class ProtocolFault(Exception):
    pass


def unique_fields(pairs):
    out = {}
    for key, value in pairs:
        if key in out:
            raise ProtocolFault('duplicate command field')
        out[key] = value
    return out


def parse(line, previous):
    if len(line) > MAX_COMMAND or not line.endswith(b'\n') or line.endswith(b'\r\n'):
        raise ProtocolFault('invalid command framing')
    obj = json.loads(line.decode('utf-8', 'strict'), object_pairs_hook=unique_fields)
    if type(obj) is not dict:
        raise ProtocolFault('command is not an object')
    typ, generation = obj.get('type'), obj.get('utterance')
    if type(typ) is not str or type(generation) is not int:
        raise ProtocolFault('invalid command type or generation')
    if typ == 'stop' and set(obj) == {'type', 'utterance'} and generation == 0:
        return typ, generation, None
    if not previous < generation <= MAX_GENERATION:
        raise ProtocolFault('non-monotonic command generation')
    if typ == 'interrupt' and set(obj) == {'type', 'utterance'}:
        return typ, generation, None
    if typ == 'speak' and set(obj) == {'type', 'utterance', 'text'}:
        text = obj['text']
        if type(text) is str and 1 <= len(text) <= 120 and text.strip():
            # Match Core's Unicode Cc control rejection without rewriting text.
            data = text.encode('utf-8', 'strict')
            if len(data) <= 600 and not any(unicodedata.category(ch) == 'Cc' for ch in text):
                return typ, generation, text
    raise ProtocolFault('invalid speak/interrupt/stop command')


def stdio_emit(message):
    data = json.dumps(message, ensure_ascii=True, separators=(',', ':')).encode('ascii') + b'\n'
    if len(data) > MAX_OUTPUT:
        raise ProtocolFault('outbound frame exceeds limit')
    sys.stdout.buffer.write(data)
    sys.stdout.buffer.flush()


def inside(root, relative, require_file=True):
    path = (root / relative).resolve(strict=True)
    try:
        path.relative_to(root)
    except ValueError as exc:
        raise ProtocolFault('dependency crosses package boundary') from exc
    if not (path.is_file() if require_file else path.is_dir()):
        raise ProtocolFault('missing package dependency')
    return path


def dependencies(root):
    suffix = '.exe' if os.name == 'nt' else ''
    renderer = inside(root, f'renderer/avatar{suffix}')
    if os.name == 'nt':
        voice = inside(root, 'voice/aetherhub-system-voice.exe')
        return str(renderer), str(voice), None
    voice = inside(root, 'voice/espeak-ng')
    data = inside(root, 'voice', require_file=False)
    for name in ('cmn_dict', 'phondata', 'phonindex', 'phontab', 'lang/sit/cmn'):
        inside(root, f'voice/espeak-ng-data/{name}')
    return str(renderer), str(voice), str(data)


def read_commands(inbox, rejected):
    # A second independent unbuffered reader prevents an input-waiting daemon
    # from holding Python's standard IO locks during abnormal engine shutdown.
    pending = bytearray()
    fd = sys.stdin.fileno()
    previous = 0
    try:
        while True:
            chunk = os.read(fd, 1024)
            if not chunk:
                if pending:
                    raise ProtocolFault('partial command at EOF')
                inbox.put(('stop', 0, None), timeout=.25)
                return
            pending.extend(chunk)
            while (end := pending.find(b'\n')) >= 0:
                command = parse(bytes(pending[:end + 1]), previous)
                del pending[:end + 1]
                inbox.put(command, timeout=.25)
                previous = command[1]
                if command[0] == 'stop':
                    return
            if len(pending) >= MAX_COMMAND:
                raise ProtocolFault('unterminated command exceeds limit')
    except (ValueError, TypeError, OSError, RecursionError, ProtocolFault, queue.Full):
        # Failure never treats queued commands as trustworthy or blocks feeding
        # them. The main loop notices the fault and tears down the whole session.
        rejected.set()


def pipeline(engine, mode, renderer, voice, data, windows_voice=False):
    commands = queue.Queue(maxsize=2)
    rejected = threading.Event()
    probe_voice = threading.Event()
    probe_shape_change = threading.Event()
    probe_prev_jpeg = None

    def emit(message):
        nonlocal probe_prev_jpeg
        if mode == 'run':
            stdio_emit(message)
        else:
            pcm = base64.b64decode(message['pcm'], validate=True)
            jpeg = base64.b64decode(message['jpeg'], validate=True)
            if len(pcm) != 3200 or not jpeg.startswith(b'\xff\xd8') or not jpeg.endswith(b'\xff\xd9'):
                raise ProtocolFault('invalid real probe output')
            if any(abs(int.from_bytes(pcm[i:i+2], 'little', signed=True)) > 128 for i in range(0, len(pcm), 2)):
                probe_voice.set()
            if probe_prev_jpeg is not None and probe_prev_jpeg != jpeg:
                probe_shape_change.set()
            probe_prev_jpeg = jpeg

    gpu = engine.CUDA(renderer, node_session=True)
    avatar = None
    try:
        avatar = engine.OriginalAvatar(gpu=gpu, voice=voice, voice_data=data,
                                       emit=emit, windows_voice=windows_voice)
        avatar.start()
        if mode == 'probe':
            avatar.command('speak', 1, PROBE_TEXT)
            deadline = time.monotonic() + 6
            while not avatar.quit.is_set() and time.monotonic() < deadline:
                if probe_voice.is_set() and probe_shape_change.is_set():
                    break
                avatar.quit.wait(.025)
            if not (probe_voice.is_set() and probe_shape_change.is_set()):
                raise ProtocolFault('real offline speech and CUDA frame probe failed')
        else:
            threading.Thread(target=read_commands, args=(commands, rejected), daemon=True).start()
            stdio_emit({'type': 'ready'})
            while not avatar.quit.is_set():
                if rejected.is_set():
                    raise ProtocolFault('local IPC command rejected')
                try:
                    command = commands.get(timeout=.04)
                except queue.Empty:
                    continue
                if rejected.is_set():
                    raise ProtocolFault('local IPC command rejected')
                avatar.command(*command)
    finally:
        if avatar is not None:
            avatar.close()
        else:
            gpu.close()
    if avatar.failure.is_set():
        raise ProtocolFault('engine pipeline failed')
    if mode == 'probe':
        stdio_emit({'capability': CAPABILITY, 'available': True})
    else:
        stdio_emit({'type': 'released'})


def main():
    if len(sys.argv) != 2 or sys.argv[1] not in ('probe', 'run'):
        raise ProtocolFault('expected probe or run')
    if os.name == 'nt':
        import msvcrt
        msvcrt.setmode(sys.stdin.fileno(), os.O_BINARY)
        msvcrt.setmode(sys.stdout.fileno(), os.O_BINARY)
    # Consume exactly the boot token without prefetching a first command.
    boot = bytearray()
    while len(boot) < 5:
        chunk = os.read(sys.stdin.fileno(), 5 - len(boot))
        if not chunk:
            break
        boot.extend(chunk)
    if boot != b'BOOT\n':
        raise ProtocolFault('missing supervised boot')
    script = Path(__file__).resolve(strict=True)
    root = script.parent.parent
    renderer, voice, data = dependencies(root)
    # -I avoids environment/user Python injection; load the fixed colocated
    # engine only after the parent has installed the process-tree boundary.
    sys.path.insert(0, str(script.parent))
    import engine
    pipeline(engine, sys.argv[1], renderer, voice, data, windows_voice=(os.name == 'nt'))


if __name__ == '__main__':
    try:
        main()
    except Exception as exc:
        # Never echo control records, utterance content, absolute paths, or secrets.
        print('Local media sidecar failed:', type(exc).__name__, file=sys.stderr)
        raise SystemExit(2)
