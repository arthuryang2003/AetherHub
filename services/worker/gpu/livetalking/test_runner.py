"""Contract/control tests (not a substitute for real hardware QA)."""
import argparse
from datetime import datetime, timedelta, timezone
from pathlib import Path
import tempfile
import time
import unittest
from unittest.mock import patch

import runner


class Client:
    def __init__(self, events):
        self.events=iter(events)
        self.requests=[]

    def request(self, action, data=None):
        self.requests.append((action,data))
        expected, status, response=next(self.events)
        assert expected==action,(expected,action)
        return status,response


class Engine:
    class Never:
        def is_set(self):
            return False
    watchdog_fired=Never()

    def __init__(self, items):
        self.items=iter(items)
        self.commands=[]

    def command(self,*args):
        self.commands.append(args)

    def next(self,_):
        return next(self.items)


def speech(turn):
    return {'type':'speak','utterance':turn,'text':'测试'}


def media(turn, final=False):
    return {'type':'packet','utterance':turn,'jpeg':'jpeg_fixture','pcm':'pcm_fixture','final':final}


class Tests(unittest.TestCase):
    def test_claim_rejects_non_local_and_bad_lease(self):
        for provider, lease in (('modal','livelease_'+'b'*48),('local-workstation','abc')):
            c=Client([('claim',200,{'provider':provider,'execution_timeout_seconds':30,
                  'run_id':'trial_'+'a'*48,'lease_token':lease})]); c.run_id=c.lease=None
            with self.assertRaises(runner.Fault): runner.claim(c)
            self.assertIsNone(c.lease)

    def test_deadline_never_extends_local_clock(self):
        now=time.monotonic(); utc=(datetime.now(timezone.utc)+timedelta(seconds=31)).isoformat()
        self.assertLessEqual(runner.utc_deadline(utc,30,now),now+30)
        with self.assertRaises(runner.Fault): runner.utc_deadline(utc,1,now)

    def test_go_nanosecond_deadline_on_python39(self):
        now=time.monotonic(); wall=datetime.now(timezone.utc)+timedelta(seconds=4)
        stamp=wall.strftime('%Y-%m-%dT%H:%M:%S.%f')
        precise=runner.utc_deadline(stamp+'999Z',30,now)
        short=runner.utc_deadline(stamp[:21]+'1Z',30,now)
        self.assertGreater(precise,now+3)
        self.assertLess(short,now+5)
        for bad in (stamp+'0+01:00',stamp+'1234Z',stamp,stamp+'999z',stamp.replace('T',' ')+ 'Z'):
            with self.assertRaises(runner.Fault): runner.utc_deadline(bad,30,now)

    def test_qa_requires_exact_loopback_with_ca(self):
        for origin in ('http://127.0.0.1:18443','https://localhost:18443',
                       'https://127.0.0.1:18443/a','https://43.142.18.248:18443'):
            args=argparse.Namespace(mode='qa-once',origin=origin,ca='not-used')
            with self.assertRaises(runner.Fault): runner.Client(args)

    def test_no_send_for_stale_packet_and_no_end_for_rejected_old_generation(self):
        response={'error':{'code':'trial_generation_stale'}}
        c=Client([('command',200,speech(1)),('command',200,speech(1)),
                  ('chunk',409,response),('command',200,speech(3)),
                  ('command',200,speech(3)),('chunk',204,{}),('end',204,{}),
                  ('command',200,{'type':'stop','utterance':3})])
        e=Engine([media(0),media(1,True),media(1),media(3,True)])
        runner.run_loop(c,e,time.monotonic()+1)
        self.assertEqual(e.commands,[('speak',1,'测试'),('speak',3,'测试')])
        self.assertEqual([(body['utterance'],body['seq']) for action,body in c.requests if action=='chunk'],[(1,1),(3,1)])
        self.assertEqual([body for action,body in c.requests if action=='end'],[{'utterance':3}])

    def test_rejected_media_aborts_without_retry(self):
        c=Client([('command',200,speech(1)),('chunk',429,{})]); e=Engine([media(1)])
        with self.assertRaises(runner.Fault): runner.run_loop(c,e,time.monotonic()+1)
        self.assertEqual([a for a,_ in c.requests],['command','chunk'])

    def test_wire_scope_and_no_redirect(self):
        with tempfile.TemporaryDirectory() as d:
            token=Path(d)/'token'; token.write_text('A'*32)
            client=runner.Client(argparse.Namespace(mode='workstation-once',token_file=str(token)))
            with patch('runner.http.client.HTTPSConnection') as cls:
                c=cls.return_value; r=c.getresponse.return_value; r.read.return_value=b''; r.status=204
                self.assertEqual(client.request('claim',{}),(204,{}))
                args=c.request.call_args[0]; self.assertEqual(args[1],runner.ROUTE+'claim')
                self.assertEqual(args[3]['Origin'],runner.PROD); self.assertNotIn('Live-Lease',args[3])
                client.run_id='trial_'+'a'*48; client.lease='livelease_'+'b'*48
                client.request('command')
                args=c.request.call_args[0]; self.assertEqual(args[1],runner.ROUTE+client.run_id+'/command')
                self.assertEqual(args[3]['Live-Lease'],client.lease)
                r.status=307
                with self.assertRaises(runner.Fault): client.request('ready',{})
                self.assertEqual(c.request.call_count,3)


if __name__=='__main__':
    unittest.main()
