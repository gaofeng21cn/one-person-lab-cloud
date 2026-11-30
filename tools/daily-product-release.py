#!/usr/bin/env python3
"""Continue native Cloud publication; never dispatch an Instance deployment."""
from datetime import datetime, timedelta
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time

REPO = os.environ.get('GITHUB_REPOSITORY') or 'gaofeng21cn/one-person-lab-cloud'
INSTANCE = 'gaofeng21cn/opl-instance-medopl'
INSTALLATION_WORKFLOWS = ('deployment-verify.yml', 'install-upgrade.yml')


def command(args, *, instance=False, data=None, timeout=300):
    env = dict(os.environ)
    if instance:
        env['GH_TOKEN'] = env['OPL_INSTANCE_EVIDENCE_TOKEN']
    result = subprocess.run(args, input=data, text=True, capture_output=True, env=env, timeout=timeout)
    if result.returncode:
        raise RuntimeError('Cloud release operation failed: ' + ' '.join(args[:3]) + '\n' + (result.stderr or result.stdout)[-1200:])
    return result.stdout


def api(path, *, instance=False, payload=None):
    args = ['gh', 'api', path]
    if payload is not None:
        args += ['--method', 'POST', '--input', '-']
    text = command(args, instance=instance, data=json.dumps(payload) if payload is not None else None)
    return json.loads(text) if text.strip() else None


def ensure_run(workflow, inputs, title):
    def matches():
        runs = api(f'repos/{REPO}/actions/workflows/{workflow}/runs?event=workflow_dispatch&per_page=100')['workflow_runs']
        return sorted([r for r in runs if r['display_title'] == title and r['head_branch'] == 'main'], key=lambda row: row['id'], reverse=True)
    runs = matches()
    if not runs:
        # Reconcile an ambiguous dispatch by its frozen input/title before retrying.
        try:
            api(f'repos/{REPO}/actions/workflows/{workflow}/dispatches', payload={'ref': 'main', 'inputs': inputs})
        except RuntimeError:
            for _ in range(12):
                runs = matches()
                if runs: break
                time.sleep(5)
            if not runs: raise
        for _ in range(12):
            runs = matches()
            if runs: break
            time.sleep(5)
    if not runs:
        raise RuntimeError('Dispatched Cloud operation is not yet reconciled')
    run = runs[0]
    if run['status'] == 'completed' and run['conclusion'] != 'success':
        previous_attempt = run['run_attempt']
        # Retry one failed native attempt while preserving its frozen identity.
        # An uncertain response is reconciled by this same run, never another POST.
        try:
            api(f"repos/{REPO}/actions/runs/{run['id']}/rerun-failed-jobs", payload={})
        except RuntimeError:
            pass
        for _ in range(12):
            observed = api(f"repos/{REPO}/actions/runs/{run['id']}")
            if observed['run_attempt'] > previous_attempt:
                run = observed
                break
            time.sleep(5)
        else:
            raise RuntimeError('Native retry has no reconciled new attempt: ' + run['html_url'])
    if run['status'] != 'completed':
        command(['gh', 'run', 'watch', str(run['id']), '--repo', REPO, '--exit-status', '--compact', '--interval', '10'], timeout=7200)
        run = api(f"repos/{REPO}/actions/runs/{run['id']}")
    if run['conclusion'] != 'success':
        raise RuntimeError('Cloud operation did not succeed')
    return run


def download(run, name, destination, *, instance=False):
    destination.mkdir(parents=True, exist_ok=True)
    command(['gh', 'run', 'download', str(run), '--repo', INSTANCE if instance else REPO,
             '--name', name, '--dir', str(destination)], instance=instance)


def installation_artifact(run):
    if not isinstance(run, dict):
        return None
    run_id = str(run.get('id', ''))
    if (not re.fullmatch(r'[1-9][0-9]*', run_id)
        or run.get('event') != 'workflow_dispatch' or run.get('head_branch') != 'main'
        or run.get('status') != 'completed' or run.get('conclusion') != 'success'):
        return None
    if run.get('path') == '.github/workflows/deployment-verify.yml':
        return f'opl-cloud-deployment-verification-{run_id}'
    attempt = str(run.get('run_attempt', ''))
    if run.get('path') == '.github/workflows/install-upgrade.yml' and re.fullmatch(r'[1-9][0-9]*', attempt):
        # The reusable workflow uploads redacted evidence.json as "-verification".
        return f'install-upgrade-{run_id}-{attempt}-verification'
    return None


def parse_run_time(value):
    try:
        timestamp = datetime.fromisoformat(value.replace('Z', '+00:00'))
    except (AttributeError, ValueError):
        return None
    return timestamp if timestamp.utcoffset() is not None else None


def installation_run(candidate, receipt_digest, root, *, candidate_created_at=None, explicit_run_id=None):
    expected = {'status': 'deployment_verified', 'productSha': candidate['product']['sha'],
                'productTree': candidate['product']['tree'], 'candidateReceiptDigest': receipt_digest,
                'cloudImageDigest': candidate['cloudImage']['indexDigest']}

    def matches(run, name):
        directory = root / str(run['id'])
        download(run['id'], name, directory, instance=True)
        try:
            value = json.loads((directory / 'evidence.json').read_text())
        except (FileNotFoundError, ValueError):
            return False
        return isinstance(value, dict) and all(value.get(key) == expected[key] for key in expected)

    if explicit_run_id:
        if not re.fullmatch(r'[1-9][0-9]*', explicit_run_id):
            raise RuntimeError('Invalid explicit Instance verification run ID')
        run = api(f'repos/{INSTANCE}/actions/runs/{explicit_run_id}', instance=True)
        name = installation_artifact(run)
        if name is None or str(run['id']) != explicit_run_id:
            raise RuntimeError('Explicit Instance verification run is not an admitted successful run')
        if not matches(run, name):
            raise RuntimeError('Explicit Instance verification receipt does not match the Candidate')
        return run['id']

    cutoff = None
    if candidate_created_at:
        created = parse_run_time(candidate_created_at)
        if created is None:
            raise RuntimeError('Invalid Candidate run creation time')
        cutoff = created - timedelta(seconds=60)

    eligible = []
    for workflow in INSTALLATION_WORKFLOWS:
        try:
            listing = api(f'repos/{INSTANCE}/actions/workflows/{workflow}/runs?status=success&per_page=100', instance=True)
        except RuntimeError as error:
            if '(HTTP 404)' not in str(error):
                raise
            continue
        for run in (listing or {}).get('workflow_runs') or []:
            name = installation_artifact(run)
            if name is None:
                continue
            if cutoff is not None:
                created = parse_run_time(run.get('created_at'))
                if created is None or created < cutoff:
                    continue
            eligible.append((run, name))

    for run, name in sorted(eligible, key=lambda entry: int(entry[0]['id']), reverse=True):
        listing = api(f"repos/{INSTANCE}/actions/runs/{run['id']}/artifacts?per_page=100", instance=True)
        artifacts = (listing or {}).get('artifacts') or []
        if any(row.get('name') == name and row.get('expired') is False for row in artifacts) and matches(run, name):
            return run['id']
    return None


def frozen_product():
    tag = os.environ['RELEASE_TAG']
    if not re.fullmatch(r'v0\.[0-9]+\.[0-9]+', tag):
        raise RuntimeError('Invalid frozen Cloud product tag')
    source = command(['git', 'rev-parse', tag+'^{commit}']).strip()
    version = json.loads(command(['git', 'show', tag+':product-version.json']))['version']
    if not re.fullmatch(r'[a-f0-9]{40}', source) or tag != 'v' + version:
        raise RuntimeError('Cloud tag does not select the product version')
    command(['git', 'fetch', 'origin', 'main', '--quiet'])
    command(['git', 'merge-base', '--is-ancestor', source, 'origin/main'])
    return {'product_sha': source, 'tag': tag}


def execute(root, identity):
    source, tag = identity['product_sha'], identity['tag']
    candidate_run = ensure_run('build-opl-cloud-candidate.yml', {'product_sha': source, 'release_tag': tag}, 'Cloud candidate ' + source)
    candidate_directory = root / 'candidate'
    download(candidate_run['id'], f"opl-cloud-candidate-{source}-{candidate_run['run_attempt']}", candidate_directory)
    command(['node', 'tools/cloud-candidate-receipt.ts', 'validate-bundle', '--bundle', str(candidate_directory)])
    receipt = candidate_directory / 'opl-cloud-candidate.json'
    candidate = json.loads(receipt.read_text())
    if candidate['product']['sha'] != source:
        raise RuntimeError('Candidate selects different product bytes')
    receipt_digest = command(['node', 'tools/cloud-candidate-receipt.ts', 'digest', '--receipt', str(receipt)]).strip()
    local = ensure_run('clean-host-qualification.yml', {'ref': source, 'cloud_image_ref': candidate['cloudImage']['indexRef'], 'mode': 'local-v2'}, 'Cloud local qualification ' + source)
    result = {'candidate_run_id': candidate_run['id'], 'candidate_receipt_digest': receipt_digest,
              'local_qualification_run_id': local['id']}
    instance = installation_run(candidate, receipt_digest, root / 'instance',
                                candidate_created_at=candidate_run.get('created_at'),
                                explicit_run_id=os.environ.get('DEPLOYMENT_VERIFY_RUN_ID', '').strip() or None)
    if instance is None:
        return {**result, 'status': 'qualification_pending', 'required_evidence': 'Same-Candidate Instance deployment verification receipt. Reuse the retained Candidate; production deployment remains Instance-owned.'}
    pulls = api(f'repos/{REPO}/commits/{source}/pulls')
    merged = [p for p in pulls if p.get('merged_at') and p.get('merge_commit_sha') == source]
    heads = {p['head']['sha'] for p in merged} | {source}
    runs = api(f'repos/{REPO}/actions/workflows/pull-request-ci.yml/runs?event=pull_request&status=success&per_page=100')['workflow_runs']
    checked = [r for r in runs if r['head_sha'] in heads]
    if not checked:
        raise RuntimeError('Exact source or identical merged PR tree has no successful complete source CI')
    source_run = max(checked, key=lambda row: row['id'])
    publication = ensure_run('release-opl-cloud-image.yml', {
        'version': tag, 'ref': source, 'candidate_run_id': str(candidate_run['id']),
        'local_qualification_run_id': str(local['id']), 'instance_deployment_verification_run_id': str(instance),
        'source_verification_run_id': str(source_run['id']), 'automation_source_run_id': os.environ['GITHUB_RUN_ID']},
        'Cloud release ' + tag + ' / ' + source)
    readback = ensure_run('release-opl-cloud-public-readback.yml', {'publication_run_id': str(publication['id'])},
                          f"Read back OPL Cloud release {publication['id']}")
    return {**result, 'status': 'published', 'publication_run_id': publication['id'], 'instance_qualification_run_id': instance,
            'source_verification_run_id': source_run['id'], 'public_readback_run_id': readback['id']}


def continuation_receipt(root):
    receipt = {'schema_version': 'opl.cloud-daily-release.v1', 'instance_deployment_dispatched': False}
    try:
        identity = frozen_product()
        receipt.update(identity)
        receipt.update(execute(root, identity))
    except Exception as error:
        receipt.update(status='blocked', reason=str(error))
    return receipt


def dispatch_tag(tag):
    if not re.fullmatch(r'v0\.[0-9]+\.[0-9]+', tag):
        raise RuntimeError('Invalid product tag')
    runs = api(f'repos/{REPO}/actions/workflows/daily-release.yml/runs?event=workflow_dispatch&per_page=100')['workflow_runs']
    selected = sorted([row for row in runs if row['head_branch'] == 'main' and row['display_title'] == 'Cloud product '+tag], key=lambda row:row['id'], reverse=True)
    if selected:
        run = selected[0]
        if run['status'] != 'completed':
            return
        if run['head_sha'] == api(f'repos/{REPO}/commits/main')['sha']:
            api(f"repos/{REPO}/actions/runs/{run['id']}/rerun", payload={})
            return
        # Updated owner orchestration must run its current main revision; the
        # immutable product tag and retained successful native runs stay fixed.
    api(f'repos/{REPO}/actions/workflows/daily-release.yml/dispatches', payload={'ref':'main','inputs':{'release_tag':tag}})


if __name__ == '__main__' and len(sys.argv) == 3 and sys.argv[1] == '--dispatch-tag':
    dispatch_tag(sys.argv[2])
elif __name__ == '__main__':
    output = Path(os.environ['RUNNER_TEMP']) / 'cloud-daily-release-result.json'
    with tempfile.TemporaryDirectory(prefix='cloud-daily-') as temporary:
        result = continuation_receipt(Path(temporary))
    output.write_text(json.dumps(result, indent=2) + '\n')
    print(json.dumps(result, indent=2))
    if os.getenv('GITHUB_STEP_SUMMARY'):
        with open(os.environ['GITHUB_STEP_SUMMARY'], 'a') as stream:
            stream.write('Cloud product pipeline: `' + result['status'] + '`.\n')
    raise SystemExit(1 if result['status'] == 'blocked' else 0)
