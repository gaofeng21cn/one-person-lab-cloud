#!/usr/bin/env python3
"""Continue native Cloud publication; never dispatch an Instance deployment."""
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import time

REPO = os.environ.get('GITHUB_REPOSITORY') or 'gaofeng21cn/one-person-lab-cloud'
SEMVER_TAG_RE = re.compile(r'^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$')
FEAT_SUBJECT_RE = re.compile(r'^feat(?:\([^)\r\n]+\))?!?:(?:\s|$)', re.IGNORECASE)
DELIVERY_PATHS = (
    'apps',
    'services',
    'packages',
    'cmd',
    'deploy',
    'tools',
    'Dockerfile',
    'go.mod',
    'go.sum',
    'package.json',
    'package-lock.json',
)

def command(args, *, data=None, timeout=300):
    result = subprocess.run(args, input=data, text=True, capture_output=True, timeout=timeout)
    if result.returncode:
        raise RuntimeError('Cloud release operation failed: ' + ' '.join(args[:3]) + '\n' + (result.stderr or result.stdout)[-1200:])
    return result.stdout


def api(path, *, payload=None):
    args = ['gh', 'api', path]
    if payload is not None:
        args += ['--method', 'POST', '--input', '-']
    text = command(args, data=json.dumps(payload) if payload is not None else None)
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


def parse_semver_tag(tag):
    match = SEMVER_TAG_RE.fullmatch(tag.strip())
    if not match:
        return None
    return tuple(int(part) for part in match.groups())


def next_version_from_tags_and_subjects(tags, subjects):
    parsed = [(parse_semver_tag(tag), tag) for tag in tags]
    valid = [item for item in parsed if item[0] is not None]
    if not valid:
        major, minor, patch = (0, 1, 0)
    else:
        (major, minor, patch), _ = max(valid, key=lambda item: item[0])
    if any(FEAT_SUBJECT_RE.match(subject.strip()) for subject in subjects if isinstance(subject, str)):
        return f'v{major}.{minor + 1}.0'
    return f'v{major}.{minor}.{patch + 1}'


def select_next_version(product_sha, *, delivery_paths=DELIVERY_PATHS):
    tags = [line.strip() for line in command(['git', 'tag', '-l', 'v*']).splitlines() if line.strip()]
    parsed = [(parse_semver_tag(tag), tag) for tag in tags]
    valid = [item for item in parsed if item[0] is not None]
    subjects = []
    if valid:
        _, latest_tag = max(valid, key=lambda item: item[0])
        base_commit = command(['git', 'rev-parse', f'{latest_tag}^{{commit}}']).strip()
        is_ancestor = subprocess.run(
            ['git', 'merge-base', '--is-ancestor', base_commit, product_sha],
            capture_output=True,
            text=True,
        )
        if is_ancestor.returncode == 0:
            argv = ['git', 'log', '--no-merges', '--format=%s', f'{base_commit}..{product_sha}']
            if delivery_paths:
                argv += ['--', *delivery_paths]
            subjects = [line.strip() for line in command(argv).splitlines() if line.strip()]
    return next_version_from_tags_and_subjects([tag for _, tag in valid], subjects)


def frozen_product(tag):
    if not SEMVER_TAG_RE.fullmatch(tag):
        raise RuntimeError('Invalid Cloud release tag')
    source = command(['git', 'rev-parse', 'refs/tags/' + tag + '^{commit}']).strip()
    if not re.fullmatch(r'[a-f0-9]{40}', source):
        raise RuntimeError('Invalid Cloud source revision')
    command(['git', 'merge-base', '--is-ancestor', source, 'origin/main'])
    return source


def continuation_receipt(tag):
    receipt = {'schema_version': 'opl.cloud-daily-release.v1', 'tag': tag, 'instance_deployment_dispatched': False}
    try:
        source = frozen_product(tag)
        receipt['product_sha'] = source
        publication = ensure_run('release-opl-cloud-image.yml',
                                 {'version': tag, 'ref': source, 'skip_clean_host': 'false'},
                                 'Cloud release ' + tag + ' / ' + source)
        receipt['publication_run_id'] = publication['id']
        release = api(f'repos/{REPO}/releases/tags/{tag}')
        if release.get('draft') or release.get('prerelease') or api(f'repos/{REPO}/commits/{tag}')['sha'] != source:
            raise RuntimeError('Published Cloud release does not match the requested source')
        receipt['status'] = 'published'
    except Exception as error:
        receipt.update(status='blocked', reason=str(error))
    return receipt


if __name__ == '__main__':
    if len(sys.argv) == 3 and sys.argv[1] == '--next-version':
        print(select_next_version(sys.argv[2]))
        raise SystemExit(0)
    if len(sys.argv) == 3 and sys.argv[1] == '--dispatch-tag':
        tag = sys.argv[2]
    elif len(sys.argv) == 1:
        tag = os.environ['RELEASE_TAG']
    else:
        raise SystemExit('usage: daily-product-release.py [--dispatch-tag vX.Y.Z | --next-version <sha>]')
    result = continuation_receipt(tag)
    output = Path(os.environ.get('RUNNER_TEMP', '.')) / 'cloud-daily-release-result.json'
    output.write_text(json.dumps(result, indent=2) + '\n')
    print(json.dumps(result, indent=2))
    raise SystemExit(1 if result['status'] == 'blocked' else 0)
