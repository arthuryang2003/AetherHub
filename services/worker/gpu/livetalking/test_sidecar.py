"""Pure IPC tests; no CUDA, voice packages, device credentials, or network."""
import json
import tempfile
import unittest
from pathlib import Path

import sidecar


def line(typ, n, **additional):
    return (json.dumps(dict(type=typ, utterance=n, **additional)) + '\n').encode()


class IPC(unittest.TestCase):
    def test_valid_commands(self):
        chinese = '您' * 120
        self.assertEqual(sidecar.parse(line('speak', 2, text=chinese), 1), ('speak', 2, chinese))
        emoji = '🙂' * 120  # default encoding emits surrogate-pair byte escapes
        self.assertEqual(sidecar.parse(line('speak', 4, text=emoji), 2), ('speak', 4, emoji))
        self.assertEqual(sidecar.parse(line('interrupt', 9), 4), ('interrupt', 9, None))
        self.assertEqual(sidecar.parse(line('stop', 0), 9), ('stop', 0, None))

    def test_reject_unknown_replay_and_invalid_payload(self):
        for raw in (
            b'{"type":"interrupt","utterance":2,"utterance":3}\n',
            b'{"type":"interrupt","utterance":2}\r\n',
            b'{"type":"interrupt","utterance":2}',
            b'1\n', line('interrupt', True), line('interrupt', 1), line('interrupt', 2**53),
            line('unknown', 2), line('interrupt', 2, voice='/outside'),
            line('speak', 2, text='  '), line('speak', 2, text='您' * 121),
            line('speak', 2, text='不\x00可'), line('speak', 2, text='不\n可'),
            line('speak', 2, text='不\u0085可'), line('speak', 2, text='\udfff'),
            b' ' * sidecar.MAX_COMMAND + b'\n',
        ):
            with self.subTest(raw=raw[:85]):
                with self.assertRaises((ValueError, sidecar.ProtocolFault)):
                    sidecar.parse(raw, 1)

    def test_reject_escape_from_package(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve() / 'package'
            root.mkdir()
            (root / 'good').write_bytes(b'data')
            out = root.parent / 'escape'
            out.write_bytes(b'outside')
            self.assertEqual(sidecar.inside(root, 'good'), root / 'good')
            with self.assertRaises(sidecar.ProtocolFault):
                sidecar.inside(root, '../escape')


if __name__ == '__main__':
    unittest.main()
