import json
import unittest

from verify_result import validate_record

FIXTURE = {
    'schema': 'aether.cuda.matrix.verify.v1', 'backend': 'cuda', 'device_count': 1,
    'device_index': 0, 'device_name': 'fixture only', 'device_uuid_hex': '1234' * 8,
    'compute_capability': [8, 6], 'driver_version': 12000, 'runtime_version': 11070,
    'gpu_elapsed_ms': 0.002, 'input_left': [[1, 2], [3, 4]], 'input_right': [[5, 6], [7, 8]],
    'output': [[19, 22], [43, 50]], 'context_released': True,
}


class RecordTests(unittest.TestCase):
    def test_structure_fixture(self):
        self.assertEqual(validate_record(json.dumps(FIXTURE).encode()), FIXTURE)

    def test_rejects_wrong_device_output_and_schema(self):
        for field, invalid in [('backend', 'cpu'), ('device_count', True), ('device_count', 2), ('context_released', False),
                               ('device_uuid_hex', '0' * 32), ('gpu_elapsed_ms', float('nan')), ('device_index', -1),
                               ('input_left', [[True, 2], [3, 4]]), ('output', [[19, 22], [43, 51]]), ('extra', None)]:
            with self.subTest(field=field, invalid=invalid), self.assertRaises(ValueError):
                validate_record(json.dumps(dict(FIXTURE, **{field: invalid})).encode())

    def test_rejects_duplicate_and_oversize(self):
        for raw in (json.dumps(FIXTURE).encode()[:-1] + b',"backend":"cuda"}', b' ' * 4097):
            with self.assertRaises(ValueError):
                validate_record(raw)


if __name__ == '__main__':
    unittest.main()
