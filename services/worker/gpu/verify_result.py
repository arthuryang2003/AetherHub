"""Validate fixed-job stdout. A valid record alone is not provider release proof."""
import argparse
import json
import math
import re
from pathlib import Path

MAX_BYTES = 4096
FIELDS = frozenset({
    'schema', 'backend', 'device_count', 'device_index', 'device_name', 'device_uuid_hex',
    'compute_capability', 'driver_version', 'runtime_version', 'gpu_elapsed_ms',
    'input_left', 'input_right', 'output', 'context_released',
})


def _object(pairs):
    values = dict(pairs)
    if len(values) != len(pairs):
        raise ValueError('duplicate JSON fields')
    return values


def _matrix(value, expected):
    return (type(value) is list and len(value) == 2 and all(
        type(row) is list and len(row) == 2 and all(type(item) is int for item in row) for row in value
    ) and value == expected)


def validate_record(data):
    if not 1 <= len(data) <= MAX_BYTES:
        raise ValueError('invalid record length')
    parsed = json.loads(data.decode('utf-8'), object_pairs_hook=_object)
    if not isinstance(parsed, dict) or parsed.keys() != FIELDS or parsed['schema'] != 'aether.cuda.matrix.verify.v1':
        raise ValueError('unrecognized record schema')
    if parsed['backend'] != 'cuda' or parsed['context_released'] is not True or type(parsed['device_count']) is not int or parsed['device_count'] != 1 or type(parsed['device_index']) is not int or parsed['device_index'] != 0:
        raise ValueError('expected one CUDA device and context cleanup')
    name = parsed['device_name']
    uuid = parsed['device_uuid_hex']
    capability = parsed['compute_capability']
    if not isinstance(name, str) or not 1 <= len(name) <= 255 or not all(32 <= ord(char) <= 126 for char in name):
        raise ValueError('invalid device name')
    if not isinstance(uuid, str) or not re.fullmatch(r'[0-9a-f]{32}', uuid) or uuid == '0' * 32:
        raise ValueError('invalid device UUID')
    if not isinstance(capability, list) or len(capability) != 2 or any(type(value) is not int or not 0 <= value <= 100 for value in capability) or capability[0] < 3:
        raise ValueError('invalid compute capability')
    if any(type(parsed[field]) is not int or not 1000 <= parsed[field] <= 999999 for field in ('driver_version', 'runtime_version')):
        raise ValueError('invalid driver/runtime evidence')
    elapsed = parsed['gpu_elapsed_ms']
    if type(elapsed) not in (int, float) or not 0 <= elapsed <= 60000 or not math.isfinite(elapsed):
        raise ValueError('invalid CUDA event time')
    if not (_matrix(parsed['input_left'], [[1, 2], [3, 4]]) and _matrix(parsed['input_right'], [[5, 6], [7, 8]]) and _matrix(parsed['output'], [[19, 22], [43, 50]])):
        raise ValueError('unexpected fixed matrix or result')
    return parsed


def main():
    cli = argparse.ArgumentParser(description='Validate local CUDA output structure; no provider calls.')
    cli.add_argument('record', type=Path)
    args = cli.parse_args()
    try:
        with args.record.open('rb') as stream:
            validate_record(stream.read(MAX_BYTES + 1))
    except (OSError, UnicodeError, ValueError, RecursionError):
        raise SystemExit('CUDA record validation failed; retain original privately for investigation.') from None
    print('PASS: fixed CUDA output record structure (not provider release proof).')


if __name__ == '__main__':
    main()
