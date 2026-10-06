"""Worker checks use only an in-memory DB, fake storage and fake provider."""
import asyncio
import json
import unittest
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch

from cryptography.fernet import Fernet
from fastapi import HTTPException
from sqlalchemy import create_engine
from sqlalchemy.pool import StaticPool

from axpace import db, schemas, worker


class WorkerChecks(unittest.IsolatedAsyncioTestCase):
    def setUp(self):
        self.engine = create_engine('sqlite://', poolclass=StaticPool, connect_args={'check_same_thread': False})
        db.meta.create_all(self.engine)
        self.objects = {}
        cipher = Fernet(Fernet.generate_key())
        self.patches = [patch.object(db, 'engine', self.engine),
            patch.object(worker.storage, 'put', lambda key, data:self.objects.__setitem__(key, data)),
            patch.object(worker.storage, 'get', lambda key:self.objects[key]),
            patch.object(worker.storage, 'remove', lambda key:self.objects.pop(key, None)),
            patch.object(worker, 'encrypt', lambda text:cipher.encrypt(text.encode()).decode()),
            patch.object(worker, 'decrypt', lambda text:cipher.decrypt(text.encode()).decode()),
            patch('axpace.service.decrypt', lambda text:text)]
        for p in self.patches: p.start()
        with db.tx() as conn:
            self.creator = db.add(conn, db.profiles, email='creator@test', display_name='Creator')['id']
            self.buyer = db.add(conn, db.profiles, email='buyer@test', display_name='Buyer')['id']
            self.order = db.add(conn, db.orders, creator_id=self.creator, buyer_id=self.buyer, status='running',
                brief='A brief', product_snapshot={'execution_mode': 'openai', 'review_required': True},
                execution_cipher=json.dumps({'agent': {'model': 'example'}, 'environment': {'type': 'none'}}),
                input_file_ids=[], revision_count=0, updated_at=db.now(), idempotency_key=db.uid())
            self.run = db.add(conn, db.runs, creator_id=self.creator, order_id=self.order['id'], status='running',
                session_id='sess_test', data={}, started_at=db.now())
        self.provider = SimpleNamespace(
            create=AsyncMock(return_value={'session_id': 'new_session', 'status': 'running', 'input_file_ids': []}),
            inspect=AsyncMock(return_value=self.result('completed')),
            find_session=AsyncMock(return_value={'session_id': 'found_session', 'status': 'running'}),
            submit_action=AsyncMock(), cancel=AsyncMock(), download_artifact=AsyncMock(return_value=b'file result'),
            delete_session=AsyncMock(), cleanup_input_files=AsyncMock(), close=AsyncMock())

    def tearDown(self):
        for p in reversed(self.patches): p.stop()
        self.engine.dispose()

    def result(self, status, turn_id='turn_new', **kwargs):
        return {'status': status, 'turn_id': turn_id, 'output_text': 'Final delivery', 'actions': [], 'artifacts': [], **kwargs}

    def current(self):
        with db.tx() as conn:
            return db.one(conn, db.runs, self.run['id']), db.one(conn, db.orders, self.order['id'])

    def deliveries(self):
        with db.tx() as conn: return db.rows(conn, db.deliveries)

    async def test_unknown_creation_recovers_dict_session_without_duplicate_create(self):
        with db.tx() as conn: db.change(conn, db.runs, self.run['id'], session_id=None, status='starting')
        self.provider.inspect.return_value = self.result('running')
        await worker.reconcile(self.run, self.provider)
        run, order = self.current()
        self.assertEqual(run['session_id'], 'found_session')
        self.assertEqual(order['status'], 'running')
        self.provider.create.assert_not_awaited()
        self.provider.find_session.assert_awaited_once_with(run['id'])

    async def test_no_match_stays_unknown_instead_of_retrying_creation(self):
        with db.tx() as conn: db.change(conn, db.runs, self.run['id'], session_id=None, status='starting')
        self.provider.find_session.return_value = None
        await worker.reconcile(self.run, self.provider)
        self.assertEqual(self.current()[0]['status'], 'unknown')
        self.provider.create.assert_not_awaited()
        self.provider.inspect.assert_not_awaited()

    async def test_failed_cancel_still_observes_completion_without_delivering(self):
        with db.tx() as conn:
            db.change(conn, db.runs, self.run['id'], status='cancel_requested')
            db.change(conn, db.orders, self.order['id'], status='cancel_requested')
        self.provider.cancel.side_effect = OSError('Connection lost')
        await worker.reconcile(self.run, self.provider)
        run, order = self.current()
        self.assertEqual(order['status'], 'cancelled')
        self.assertEqual(run['status'], 'cancelled')
        self.assertEqual(self.deliveries(), [])
        self.provider.inspect.assert_awaited_once()

    async def test_cancel_after_crash_before_message_send_does_not_start_new_turn(self):
        with db.tx() as conn:
            db.change(conn, db.runs, self.run['id'], status='cancel_requested',
                      data={'pending_submission': {'id': 'unsent'}, 'after_turn_id': 'old_turn'})
            db.change(conn, db.orders, self.order['id'], status='cancel_requested')
        await worker.reconcile(self.run, self.provider)
        self.provider.delete_session.assert_awaited_once_with('sess_test')
        self.provider.submit_action.assert_not_awaited()
        self.assertEqual(self.current()[0]['status'], 'cancelled')
        self.assertTrue(self.current()[0]['data']['session_deleted'])

    async def test_artifacts_persist_before_delivery_and_cleanup_retries_in_stages(self):
        worker.update_data(self.run['id'], input_file_ids=['file_input'])
        self.provider.inspect.return_value = self.result('completed', artifacts=[{'id': 'artifact', 'path': '/workspace/outputs/report.txt'}])
        self.provider.download_artifact.side_effect = [OSError('Temporary download failure'), b'file result']
        with self.assertRaises(OSError): await worker.reconcile(self.run, self.provider)
        self.assertEqual(self.deliveries(), [])
        self.provider.delete_session.assert_not_awaited()
        await worker.reconcile(self.run, self.provider)
        run, order = self.current()
        self.assertEqual(order['status'], 'review')
        self.assertEqual(list(self.objects.values()), [b'file result'])
        self.assertEqual(len(self.deliveries()), 1)
        self.assertFalse(self.deliveries()[0]['published'])
        self.provider.cleanup_input_files.side_effect = [OSError('Temporary cleanup failure'), None]
        await worker.cleanup(run, self.provider)
        self.assertTrue(self.current()[0]['data']['session_deleted'])
        self.assertFalse(self.current()[0]['data'].get('cleaned_up', False))
        await worker.cleanup(run, self.provider)
        self.provider.delete_session.assert_awaited_once_with('sess_test')
        self.assertTrue(self.current()[0]['data']['cleaned_up'])

    async def test_continuation_is_persisted_before_send_and_replayed_with_same_key(self):
        body = schemas.Action(action='input', text='Follow up', submission_id='submission-123')
        self.provider.inspect.return_value = self.result('completed', turn_id='old_turn')
        first_key = []

        async def ambiguous_send(session_id, event, idempotency_key):
            current, _ = self.current()
            self.assertEqual(current['data']['after_turn_id'], 'old_turn')
            self.assertNotIn('Follow up', json.dumps(current['data']))
            first_key.append(idempotency_key)
            await worker.reconcile(current, self.provider)  # Competing worker cannot finalize the old turn.
            self.assertEqual(self.deliveries(), [])
            raise OSError('Response lost')

        self.provider.submit_action.side_effect = ambiguous_send
        with self.assertRaises(OSError): await worker.remote_action(self.run, self.provider, body)
        self.assertIsNotNone(self.current()[0]['data']['pending_submission'])
        self.provider.submit_action.side_effect = None
        self.provider.inspect.return_value = self.result('running', turn_id=None)
        await worker.reconcile(self.run, self.provider)
        self.assertEqual(self.provider.submit_action.call_args.kwargs['idempotency_key'], first_key[0])
        self.assertEqual(self.provider.inspect.call_args.kwargs['after_turn_id'], 'old_turn')
        self.assertEqual(self.deliveries(), [])
        await worker.remote_action(self.run, self.provider, body)  # Same accepted request is a no-op.
        self.assertEqual(self.provider.submit_action.await_count, 2)
        self.provider.inspect.return_value = self.result('completed', turn_id='new_turn', output_text='New delivery')
        await worker.reconcile(self.run, self.provider)
        self.assertEqual(self.deliveries()[0]['text'], 'New delivery')

    async def test_approval_route_cannot_submit_other_events_or_unknown_requests(self):
        for event in ({'type': 'agent.session.input.cancel'},
                      {'type': 'agent.session.input.computer_use_approval_request_result', 'request_id': 'unknown', 'response': {}}):
            with self.assertRaises(HTTPException) as context:
                await worker.remote_action(self.run, self.provider, schemas.Action(action='approval', event=event, submission_id=db.uid()))
            self.assertEqual(context.exception.status_code, 422)
        self.provider.submit_action.assert_not_awaited()

    async def test_lease_blocks_competing_observers_and_stale_owner(self):
        _, token = worker.claim(self.run['id'])
        self.assertIsNone(worker.claim(self.run['id']))
        await worker.reconcile(self.run, self.provider)
        self.provider.inspect.assert_not_awaited()
        worker.update_data(self.run['id'], observer_until=0)
        _, replacement = worker.claim(self.run['id'])
        with self.assertRaises(HTTPException): worker.renew(self.run['id'], token)
        worker.release(self.run['id'], token)
        self.assertEqual(self.current()[0]['data']['observer_token'], replacement)
        worker.release(self.run['id'], replacement)

    async def test_concurrent_launches_create_once_and_include_recovery_metadata(self):
        with db.tx() as conn:
            conn.execute(db.runs.delete())
            db.change(conn, db.orders, self.order['id'], status='queued')
        with patch.object(worker, 'provider_for', return_value=self.provider):
            await asyncio.gather(worker.launch(self.order), worker.launch(self.order))
        self.provider.create.assert_awaited_once()
        with db.tx() as conn: runs = db.rows(conn, db.runs)
        self.assertEqual(len(runs), 1)
        self.assertEqual(self.provider.create.call_args.args[0]['metadata']['axpace_run_id'], runs[0]['id'])

    async def test_capacity_wait_is_explained_once_without_starting_a_run(self):
        with db.tx() as conn: db.change(conn, db.orders, self.order['id'], status='queued')
        for code in (409, 429):
            with patch.object(worker.svc, 'start_run', side_effect=HTTPException(code, 'Capacity limit')):
                await worker.launch(self.order)
                await worker.launch(self.order)
        with db.tx() as conn:
            events = db.rows(conn, db.events, db.events.c.kind == 'capacity_wait')
            self.assertEqual(len(events), 2)
            self.assertIn('2 concurrent', events[0]['text'])
            self.assertIn('00:00 Asia/Seoul', events[1]['text'])
            self.assertEqual(len(db.rows(conn, db.runs)), 1)
        self.assertEqual(self.current()[1]['status'], 'queued')
        self.provider.create.assert_not_awaited()


if __name__ == '__main__': unittest.main()
