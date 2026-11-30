import importlib.util
import json
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import call, patch

ROOT = Path(__file__).resolve().parents[2]
spec = importlib.util.spec_from_file_location('daily_cloud_release', ROOT / 'tools/daily-product-release.py')
daily = importlib.util.module_from_spec(spec)
spec.loader.exec_module(daily)

CANDIDATE = {'product': {'sha': 'a' * 40, 'tree': 'b' * 40},
             'cloudImage': {'indexDigest': 'sha256:' + 'c' * 64, 'indexRef': 'fixture-image'}}
RECEIPT_DIGEST = 'sha256:' + 'd' * 64
EVIDENCE = {'status': 'deployment_verified', 'productSha': CANDIDATE['product']['sha'],
            'productTree': CANDIDATE['product']['tree'], 'candidateReceiptDigest': RECEIPT_DIGEST,
            'cloudImageDigest': CANDIDATE['cloudImage']['indexDigest']}
INSTANCE_ACTIONS = f'repos/{daily.INSTANCE}/actions'


def instance_run(run_id, workflow, **fields):
    return {'id': run_id, 'path': f'.github/workflows/{workflow}', 'event': 'workflow_dispatch',
            'head_branch': 'main', 'status': 'completed', 'conclusion': 'success', 'run_attempt': 2, **fields}


def write_evidence(directory, value=EVIDENCE):
    directory.mkdir(parents=True)
    (directory / 'evidence.json').write_text(json.dumps(value))


class DailyCloudRelease(unittest.TestCase):
    def test_auto_discovery_filters_stale_runs_before_artifact_calls_and_orders_both_workflows(self):
        standalone = 'deployment-verify.yml'
        upgrade = 'install-upgrade.yml'
        responses = {
            f'{INSTANCE_ACTIONS}/workflows/{standalone}/runs?status=success&per_page=100': {'workflow_runs': [
                instance_run(40, standalone, created_at='2026-11-30T11:59:00Z'),
                instance_run(99, standalone, created_at='2026-11-30T11:58:59Z'),
            ]},
            f'{INSTANCE_ACTIONS}/workflows/{upgrade}/runs?status=success&per_page=100': {'workflow_runs': [
                instance_run(42, upgrade, created_at='2026-11-30T20:00:00+08:00'),
                instance_run(100, upgrade, created_at='2026-11-29T12:00:00Z'),
                instance_run(101, upgrade),
            ]},
            f'{INSTANCE_ACTIONS}/runs/42/artifacts?per_page=100': {'artifacts': [
                {'name': 'install-upgrade-42-2-verification', 'expired': False},
            ]},
            f'{INSTANCE_ACTIONS}/runs/40/artifacts?per_page=100': {'artifacts': [
                {'name': 'opl-cloud-deployment-verification-40', 'expired': False},
            ]},
        }

        def download(run_id, name, directory, *, instance):
            self.assertTrue(instance)
            write_evidence(directory, {**EVIDENCE, 'productTree': '0' * 40} if run_id == 42 else EVIDENCE)

        with TemporaryDirectory() as temp, patch.object(daily, 'api', side_effect=lambda path, **_: responses[path]) as api, \
                patch.object(daily, 'download', side_effect=download) as fetch:
            root = Path(temp)
            self.assertEqual(daily.installation_run(CANDIDATE, RECEIPT_DIGEST, root,
                                                    candidate_created_at='2026-11-30T12:00:00Z'), 40)
        self.assertEqual(api.call_args_list, [call(path, instance=True) for path in responses])
        self.assertEqual(fetch.call_args_list, [
            call(42, 'install-upgrade-42-2-verification', root / '42', instance=True),
            call(40, 'opl-cloud-deployment-verification-40', root / '40', instance=True),
        ])

    def test_discovery_skips_empty_and_missing_workflows(self):
        with patch.object(daily, 'api', side_effect=[None, RuntimeError('Not Found (HTTP 404)')]) as api, \
                patch.object(daily, 'download') as fetch:
            self.assertIsNone(daily.installation_run(CANDIDATE, RECEIPT_DIGEST, ROOT))
        self.assertEqual(api.call_count, 2)
        fetch.assert_not_called()

    def test_explicit_run_queries_only_the_selected_run_and_downloads_its_redacted_receipt(self):
        for workflow, name in [('deployment-verify.yml', 'opl-cloud-deployment-verification-27'),
                               ('install-upgrade.yml', 'install-upgrade-27-2-verification')]:
            with self.subTest(workflow=workflow), TemporaryDirectory() as temp:
                root = Path(temp)
                run = instance_run(27, workflow, created_at='2026-01-01T00:00:00Z')
                with patch.object(daily, 'api', return_value=run) as api, \
                        patch.object(daily, 'download', side_effect=lambda _id, _name, dest, **_: write_evidence(dest)) as fetch:
                    self.assertEqual(daily.installation_run(CANDIDATE, RECEIPT_DIGEST, root, explicit_run_id='27',
                                                            candidate_created_at='2026-11-30T12:00:00Z'), 27)
                api.assert_called_once_with(f'{INSTANCE_ACTIONS}/runs/27', instance=True)
                fetch.assert_called_once_with(27, name, root / '27', instance=True)

    def test_explicit_run_rejects_invalid_ids_provenance_and_candidate_evidence(self):
        with patch.object(daily, 'api') as api:
            for run_id in ['0', '017', '17/artifacts', '-1', '17\n']:
                with self.subTest(run_id=run_id), self.assertRaises(RuntimeError):
                    daily.installation_run(CANDIDATE, RECEIPT_DIGEST, ROOT, explicit_run_id=run_id)
            api.assert_not_called()

        run = instance_run(27, 'install-upgrade.yml')
        for change in [{'id': 28}, {'head_branch': 'feature'}, {'event': 'workflow_call'},
                       {'status': 'in_progress'}, {'conclusion': 'failure'}, {'run_attempt': 0},
                       {'path': '.github/workflows/deploy.yml'}, {'path': '.github/workflows/first-install.yml'}]:
            with self.subTest(change=change), patch.object(daily, 'api', return_value={**run, **change}), \
                    patch.object(daily, 'download') as fetch, self.assertRaises(RuntimeError):
                daily.installation_run(CANDIDATE, RECEIPT_DIGEST, ROOT, explicit_run_id='27')
            fetch.assert_not_called()
        for field in EVIDENCE:
            with self.subTest(field=field), TemporaryDirectory() as temp, patch.object(daily, 'api', return_value=run), \
                    patch.object(daily, 'download', side_effect=lambda _id, _name, dest, **_:
                                 write_evidence(dest, {**EVIDENCE, field: 'wrong'})), self.assertRaises(RuntimeError):
                daily.installation_run(CANDIDATE, RECEIPT_DIGEST, Path(temp), explicit_run_id='27')

    def test_continuation_chains_successful_publication_to_public_readback(self):
        tag, source = 'v0.1.21', CANDIDATE['product']['sha']
        created_at = '2026-11-30T12:00:00Z'
        with TemporaryDirectory() as temp, patch.dict(daily.os.environ, {'GITHUB_RUN_ID': '88', 'DEPLOYMENT_VERIFY_RUN_ID': ' 27 '}):
            root = Path(temp)
            directory = root / 'candidate'
            directory.mkdir()
            (directory / 'opl-cloud-candidate.json').write_text(json.dumps(CANDIDATE))
            with patch.object(daily, 'ensure_run', side_effect=[
                {'id': 20, 'run_attempt': 1, 'created_at': created_at}, {'id': 21}, {'id': 29}, {'id': 30},
            ]) as ensure, patch.object(daily, 'installation_run', return_value=27) as installation, \
                    patch.object(daily, 'download'), patch.object(daily, 'command', return_value=RECEIPT_DIGEST), \
                    patch.object(daily, 'api', side_effect=[[], {'workflow_runs': [{'id': 28, 'head_sha': source}]}]):
                result = daily.execute(root, {'product_sha': source, 'tag': tag})
        installation.assert_called_once_with(CANDIDATE, RECEIPT_DIGEST, root / 'instance',
                                             candidate_created_at=created_at, explicit_run_id='27')
        self.assertEqual(ensure.call_args_list[-2:], [
            call('release-opl-cloud-image.yml', {
                'version': tag, 'ref': source, 'candidate_run_id': '20', 'local_qualification_run_id': '21',
                'instance_deployment_verification_run_id': '27', 'source_verification_run_id': '28',
                'automation_source_run_id': '88',
            }, f'Cloud release {tag} / {source}'),
            call('release-opl-cloud-public-readback.yml', {'publication_run_id': '29'}, 'Read back OPL Cloud release 29'),
        ])
        self.assertEqual(result, {
            'status': 'published', 'candidate_run_id': 20, 'candidate_receipt_digest': RECEIPT_DIGEST,
            'local_qualification_run_id': 21, 'instance_qualification_run_id': 27, 'source_verification_run_id': 28,
            'publication_run_id': 29, 'public_readback_run_id': 30,
        })

    def test_blocked_continuation_keeps_only_verified_frozen_identity(self):
        tag = 'v0.1.21'
        source = 'a' * 40
        outputs = [source, '{"version":"0.1.21"}', '', '']
        with patch.dict(daily.os.environ, {'RELEASE_TAG': tag}), \
                patch.object(daily, 'command', side_effect=outputs), \
                patch.object(daily, 'ensure_run', side_effect=RuntimeError('candidate failed')):
            receipt = daily.continuation_receipt(ROOT)
        self.assertEqual(receipt, {'schema_version': 'opl.cloud-daily-release.v1',
                                  'instance_deployment_dispatched': False, 'status': 'blocked',
                                  'reason': 'candidate failed', 'tag': tag, 'product_sha': source})

        outputs = [source, '{"version":"0.1.21"}', '', RuntimeError('tag source is not on main')]
        with patch.dict(daily.os.environ, {'RELEASE_TAG': tag}), \
                patch.object(daily, 'command', side_effect=outputs), \
                patch.object(daily, 'ensure_run') as ensure_run:
            receipt = daily.continuation_receipt(ROOT)
        ensure_run.assert_not_called()
        self.assertEqual(receipt, {'schema_version': 'opl.cloud-daily-release.v1',
                                  'instance_deployment_dispatched': False, 'status': 'blocked',
                                  'reason': 'tag source is not on main'})

    def test_unknown_dispatch_reconciles_the_same_run_without_another_post(self):
        row = {'id': 123, 'head_branch': 'main', 'display_title': 'fixture frozen source',
               'status': 'completed', 'conclusion': 'success', 'html_url': 'https://example.invalid/123'}
        calls = []
        def api(path, *, instance=False, payload=None):
            calls.append((path, payload))
            if payload is not None:
                raise RuntimeError('synthetic dispatch response lost')
            if len(calls) == 1:
                return {'workflow_runs': []}
            return {'workflow_runs': [row]}
        with patch.object(daily, 'api', api), patch.object(daily.time, 'sleep'):
            self.assertEqual(daily.ensure_run('fixture.yml', {'product_sha': 'a' * 40}, row['display_title'])['id'], 123)
        self.assertEqual(sum(payload is not None for _, payload in calls), 1)

    def test_unknown_native_retry_resumes_the_same_failed_run_once(self):
        old = {'id': 456, 'head_branch': 'main', 'display_title': 'fixed source',
               'status': 'completed', 'conclusion': 'failure', 'run_attempt': 1,
               'html_url': 'https://example.invalid/456'}
        observed = {**old, 'status': 'in_progress', 'conclusion': None, 'run_attempt': 2}
        completed = {**observed, 'status': 'completed', 'conclusion': 'success'}
        posts = []
        reads = [observed, completed]
        def api(path, *, instance=False, payload=None):
            if 'workflow_dispatch' in path: return {'workflow_runs': [old]}
            if payload is not None:
                posts.append(path)
                raise RuntimeError('synthetic lost retry response')
            return reads.pop(0)
        with patch.object(daily, 'api', api), patch.object(daily, 'command') as command:
            result = daily.ensure_run('fixture.yml', {}, 'fixed source')
        self.assertEqual((result['id'], result['run_attempt'], result['conclusion']), (456, 2, 'success'))
        self.assertEqual(posts, [f'repos/{daily.REPO}/actions/runs/456/rerun-failed-jobs'])
        self.assertEqual(command.call_count, 1)

    def test_completed_continuation_uses_updated_main_orchestration(self):
        row = {'id': 123, 'head_branch': 'main', 'head_sha': 'a' * 40,
               'display_title': 'Cloud product v0.1.9', 'status': 'completed'}
        calls = []
        def api(path, *, instance=False, payload=None):
            calls.append((path, payload))
            if 'commits/main' in path: return {'sha': 'b' * 40}
            return {'workflow_runs': [row]}
        with patch.object(daily, 'api', api): daily.dispatch_tag('v0.1.9')
        posts = [(path, payload) for path, payload in calls if payload is not None]
        self.assertEqual(posts, [(f'repos/{daily.REPO}/actions/workflows/daily-release.yml/dispatches',
                                 {'ref': 'main', 'inputs': {'release_tag': 'v0.1.9'}})])

    def test_tag_entry_reuses_in_progress_main_continuation(self):
        row = {'id': 123, 'head_branch': 'main', 'display_title': 'Cloud product v0.1.9',
               'status': 'in_progress'}
        with patch.object(daily, 'api', return_value={'workflow_runs': [row]}) as api:
            daily.dispatch_tag('v0.1.9')
            self.assertEqual(api.call_count, 1)


if __name__ == '__main__': unittest.main()
