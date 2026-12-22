"""End-to-end offline eSpeak NG voice smoke test; not a speech-quality assessment."""

import argparse
import hashlib
import io
import json
import subprocess
import sys
import wave
from array import array
from pathlib import Path


PHRASES = (
    "您好，今天阳光明媚。",
    "今晚月亮升起来了，我们去公园散步。",
)


def call(executable, data_parent, *args, text=None):
    return subprocess.run(
        [str(executable), "--path=.", *args],
        cwd=data_parent,
        input=text.encode("utf-8") if text is not None else b"",
        capture_output=True,
        check=True,
        timeout=10,
    ).stdout


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--executable", required=True, type=Path)
    parser.add_argument("--data-parent", required=True, type=Path,
                        help="directory containing espeak-ng-data (not espeak-ng-data itself)")
    args = parser.parse_args()
    executable = args.executable.resolve(strict=True)
    data_parent = args.data_parent.resolve(strict=True)
    for required in ("lang/sit/cmn", "cmn_dict", "phondata"):
        if not (data_parent / "espeak-ng-data" / required).is_file():
            raise SystemExit(f"missing eSpeak NG data: {required}")

    voices = call(executable, data_parent, "--voices=cmn").decode("utf-8", "replace")
    if not any(line.split()[1:2] == ["cmn"] for line in voices.splitlines()):
        raise SystemExit("missing exact built-in cmn voice")

    results = []
    for phrase in PHRASES:
        wav = call(executable, data_parent, "--stdout", "--stdin", "-b", "1", "-v", "cmn",
                   "-s", "155", text=phrase)
        with wave.open(io.BytesIO(wav), "rb") as audio:
            rate = audio.getframerate()
            if (audio.getnchannels(), audio.getsampwidth(), audio.getcomptype()) != (1, 2, "NONE"):
                raise SystemExit("expected signed mono PCM16 WAV")
            if not 8000 <= rate <= 48000:
                raise SystemExit("invalid WAV sample rate")
            # eSpeak's stdout WAV carries a sentinel size since it cannot seek back.
            # Read bounded actual PCM bytes rather than trusting WAV frame metadata.
            samples = audio.readframes(rate * 12 + 1)
        frames, remainder = divmod(len(samples), 2)
        if remainder or not rate // 4 <= frames <= rate * 12:
            raise SystemExit("invalid duration or partial PCM16 sample")
        values = array("h", samples)
        if sys.byteorder != "little":
            values.byteswap()
        if sum(abs(sample) > 128 for sample in values) < rate // 20:
            raise SystemExit("output did not contain enough non-silent samples")
        results.append({"rate_hz": rate, "pcm_frames": frames, "peak": max(map(abs, values)),
                        "sha256_pcm": hashlib.sha256(samples).hexdigest()})
    if results[0]["sha256_pcm"] == results[1]["sha256_pcm"]:
        raise SystemExit("different inputs unexpectedly yielded identical audio")
    print(json.dumps({"voice": "cmn", "probes": results}, indent=2))


if __name__ == "__main__":
    main()
