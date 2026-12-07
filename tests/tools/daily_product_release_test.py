import importlib.util
from pathlib import Path
import unittest
from unittest.mock import call, patch

script = Path(__file__).resolve().parents[2] / 'tools/daily-product-release.py'
spec = importlib.util.spec_from_file_location('daily_product_release', script)
daily = importlib.util.module_from_spec(spec)
spec.loader.exec_module(daily)

TAG = 'v0.1.33'
SHA = 'a' * 40
RUN = {'id': 29, 'run_attempt': 1, 'status': 'completed', 'conclusion': 'success',
       'display_title': f'Cloud release {TAG} / {SHA}', 'head_branch': 'main'}
TITLE = RUN['display_title']
INPUTS = {'version': TAG, 'ref': SHA, 'skip_clean_host': 'false'}
WORKFLOW = 'release-opl-cloud-image.yml'


class DailyProductReleaseTests(unittest.TestCase):
    def test_tag_must_resolve_to_canonical_main_commit(self):
        with patch.object(daily, 'command', side_effect=[SHA + '\n', '']) as command:
            self.assertEqual(daily.frozen_product(TAG), SHA)
            self.assertEqual(command.call_args_list, [
                call(['git', 'rev-parse', f'refs/tags/{TAG}^{{commit}}']),
                call(['git', 'merge-base', '--is-ancestor', SHA, 'origin/main']),
            ])
        with patch.object(daily, 'command', side_effect=[SHA + '\n', '']) as command:
            self.assertEqual(daily.frozen_product('v1.0.0'), SHA)
        with self.assertRaisesRegex(RuntimeError, 'Invalid Cloud release tag'):
            daily.frozen_product('v01.0.0')
        with self.assertRaisesRegex(RuntimeError, 'Invalid Cloud release tag'):
            daily.frozen_product('main')

    def test_next_version_follows_conventional_commits_without_v0_ceiling(self):
        self.assertEqual(daily.next_version_from_tags_and_subjects([], ['fix: init']), 'v0.1.1')
        self.assertEqual(daily.next_version_from_tags_and_subjects(['v0.1.66'], ['fix: bug', 'chore: deps']), 'v0.1.67')
        self.assertEqual(daily.next_version_from_tags_and_subjects(['v0.1.66'], ['feat(api): add endpoint']), 'v0.2.0')
        self.assertEqual(daily.next_version_from_tags_and_subjects(['v0.9.9', 'v0.10.0'], ['fix: patch']), 'v0.10.1')
        self.assertEqual(daily.next_version_from_tags_and_subjects(['v0.10.0', 'v1.0.0'], ['fix: after ga']), 'v1.0.1')
        self.assertEqual(daily.next_version_from_tags_and_subjects(['v1.0.0'], ['feat!: breaking']), 'v1.1.0')

    def test_uses_only_forward_publication_and_public_tag_identity(self):
        with patch.object(daily, 'frozen_product', return_value=SHA), \
             patch.object(daily, 'ensure_run', return_value=RUN) as run, \
             patch.object(daily, 'api', side_effect=[{'draft': False, 'prerelease': False}, {'sha': SHA}]) as api:
            self.assertEqual(daily.continuation_receipt(TAG), {
                'schema_version': 'opl.cloud-daily-release.v1', 'tag': TAG, 'product_sha': SHA,
                'status': 'published', 'publication_run_id': 29, 'instance_deployment_dispatched': False,
            })
            run.assert_called_once_with(WORKFLOW, INPUTS, TITLE)
            self.assertEqual(api.call_args_list, [
                call(f'repos/{daily.REPO}/releases/tags/{TAG}'),
                call(f'repos/{daily.REPO}/commits/{TAG}'),
            ])

    def test_different_public_tag_commit_blocks(self):
        with patch.object(daily, 'frozen_product', return_value=SHA), \
             patch.object(daily, 'ensure_run', return_value=RUN), \
             patch.object(daily, 'api', side_effect=[{'draft': False, 'prerelease': False}, {'sha': 'b' * 40}]):
            self.assertEqual(daily.continuation_receipt(TAG)['status'], 'blocked')

    def test_ambiguous_dispatch_reconciles_without_reposting(self):
        with patch.object(daily, 'api', side_effect=[
            {'workflow_runs': []}, RuntimeError('dispatch response lost'), {'workflow_runs': [RUN]}, {'workflow_runs': [RUN]}
        ]) as api:
            self.assertEqual(daily.ensure_run(WORKFLOW, INPUTS, TITLE), RUN)
            posts = [request for request in api.call_args_list if 'payload' in request.kwargs]
            self.assertEqual(posts, [call(f'repos/{daily.REPO}/actions/workflows/{WORKFLOW}/dispatches',
                                          payload={'ref': 'main', 'inputs': INPUTS})])

    def test_reruns_failed_jobs_with_the_same_run(self):
        failed = {**RUN, 'conclusion': 'failure'}
        completed = {**RUN, 'run_attempt': 2}
        with patch.object(daily, 'api', side_effect=[{'workflow_runs': [failed]}, None, completed]) as api:
            self.assertEqual(daily.ensure_run(WORKFLOW, INPUTS, TITLE), completed)
            self.assertEqual(api.call_args_list[1],
                             call(f'repos/{daily.REPO}/actions/runs/29/rerun-failed-jobs', payload={}))


if __name__ == '__main__':
    unittest.main()
