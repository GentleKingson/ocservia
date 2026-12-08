#!/usr/bin/env python3
"""Record full checks and qualify the exact artifacts from Release Check."""

import hashlib
import io
import json
import os
from pathlib import Path
import re
import subprocess
import sys
from urllib.parse import urlencode
from zipfile import BadZipFile, ZipFile


PRODUCTS = ('agent_amd64', 'agent_arm64', 'controller_amd64', 'controller_arm64')
VERSION = re.compile(r'[0-9]+\.[0-9]+\.[0-9]+(?:-rc\.[1-9][0-9]*)?')
SHA = re.compile(r'[0-9a-f]{40}')
DIGEST = re.compile(r'[0-9a-f]{64}')


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def positive(value):
    return type(value) is int and value > 0


def gh(repo, path, *args):
    return subprocess.run(['gh', 'api', f'repos/{repo}/{path}', *args],
                          stdout=subprocess.PIPE, check=True).stdout


def list_items(repo, path, key=None, **params):
    query = urlencode({'per_page': 100, **params})
    pages = json.loads(gh(repo, f'{path}?{query}', '--paginate', '--slurp'))
    require(isinstance(pages, list) and pages, f'Unexpected paginated response: {path}')
    arrays = pages if key is None else [page[key] for page in pages]
    require(all(isinstance(items, list) for items in arrays), f'Expected array pages: {path}')
    return [item for items in arrays for item in items]


def artifact_digest(data):
    return 'sha256:' + hashlib.sha256(data).hexdigest()


def artifacts(repo, run_id):
    return {item['id']: item for item in list_items(repo, f'actions/runs/{run_id}/artifacts', 'artifacts')}


def artifact(items, artifact_id, prefix):
    item = items.get(artifact_id)
    require(positive(artifact_id) and item is not None and not item['expired']
            and item['name'].startswith(prefix),
            f'Missing, expired or unexpected artifact {artifact_id} ({prefix}); rebuild and re-qualify if needed')
    return item


def coordinates(run, version):
    return {'sha': run['head_sha'], 'version': version, 'run_id': run['id'], 'attempt': run['run_attempt']}


def full_checks(sha, baseline):
    require(SHA.fullmatch(baseline) and baseline != sha, 'Invalid full-check contract baseline')
    return {'profile': 'full', 'contract_base_sha': baseline}


def read_record(repo, items, run, version):
    name = f'release-check-{run["id"]}-{run["run_attempt"]}'
    matching = [item for item in items.values() if item['name'] == name]
    require(len(matching) == 1, f'Expected one {name} artifact: {run["html_url"]}')
    item = artifact(items, matching[0]['id'], name)
    data = gh(repo, f'actions/artifacts/{item["id"]}/zip')
    require(artifact_digest(data) == item['digest'], f'Artifact digest mismatch: {name}')
    filename = 'release-check.json'
    with ZipFile(io.BytesIO(data)) as archive:
        require(archive.namelist() == [filename], f'Unexpected files in {name}')
        record = json.loads(archive.read(filename))
    require(record['schema'] == 3 and record['candidate'] == coordinates(run, version),
            f'Candidate mismatch in {name}')
    checks = record['checks']
    require(checks == full_checks(run['head_sha'], checks['contract_base_sha']), f'Invalid full checks in {name}')
    return record, item['id']


def qualify(repo, sha, version):
    runs = list_items(repo, 'actions/workflows/release-check.yml/runs', 'workflow_runs',
                      branch='main', head_sha=sha, event='workflow_dispatch')
    run = max((run for run in runs
               if run['event'] == 'workflow_dispatch' and run['head_sha'] == sha and run['head_branch'] == 'main'
               and (run['head_repository'] or {}).get('full_name', '').lower() == repo.lower()
               and run['display_title'] == f'Release Check v{version}'),
              key=lambda run: run['run_number'], default=None)
    require(run is not None, f'No Release Check on main for {sha} / v{version}')
    require(run['status'] == 'completed' and run['conclusion'] == 'success',
            f'Expected a successful run: {run["html_url"]} ({run["status"]}/{run["conclusion"]})')
    items = artifacts(repo, run['id'])
    record, receipt_id = read_record(repo, items, run, version)
    outputs = {'qualification_run_id': run['id'], 'qualification_id': receipt_id,
               'qualification_url': run['html_url']}
    for key in PRODUCTS:
        kind, arch = key.split('_')
        product = record['products'][key]
        prefix = 'agent-packages' if kind == 'agent' else 'controller-images'
        artifact(items, product['id'], f'{prefix}-{arch}-{run["id"]}-')
        require(DIGEST.fullmatch(product['manifest_sha256']), f'Invalid product manifest digest: {key}')
        outputs[f'{key}_id'] = product['id']
        outputs[f'{key}_sha256'] = product['manifest_sha256']
    asset = record['assets']
    item = artifact(items, asset['id'], f'release-assets-{run["id"]}-')
    require(item['digest'] == 'sha256:' + asset['sha256'], 'Release assets digest mismatch')
    outputs['assets_id'] = asset['id']
    return outputs


def write_outputs(values):
    with open(os.environ['GITHUB_OUTPUT'], 'a') as stream:
        for key, value in values.items():
            require('\n' not in str(value) and '\r' not in str(value), f'Invalid output: {key}')
            print(f'{key}={value}', file=stream)


def write_record(sha, version):
    env = os.environ
    run = {'head_sha': sha, 'id': int(env['GITHUB_RUN_ID']), 'run_attempt': int(env['GITHUB_RUN_ATTEMPT'])}
    record = {
        'schema': 3,
        'candidate': coordinates(run, version),
        'products': {
            key: {'id': int(env[f'{key.upper()}_ID']), 'manifest_sha256': env[f'{key.upper()}_SHA256']}
            for key in PRODUCTS},
        'assets': {'id': int(env['ASSETS_ID']), 'sha256': env['ASSETS_SHA256']},
        'checks': full_checks(sha, env['CONTRACT_BASE_SHA']),
    }
    (Path(env['RUNNER_TEMP']) / 'release-check.json').write_text(json.dumps(record) + '\n')


def main():
    phase = sys.argv[1]
    sha, version = os.environ['GITHUB_SHA'], os.environ['VERSION']
    require(SHA.fullmatch(sha) and VERSION.fullmatch(version), 'Invalid candidate SHA or version')
    require(phase == 'record-check', f'Unknown evidence phase: {phase}')
    write_record(sha, version)


if __name__ == '__main__':
    try:
        main()
    except (RuntimeError, OSError, ValueError, KeyError, TypeError, BadZipFile, subprocess.CalledProcessError) as error:
        sys.exit(f'Release evidence failed: {error}')
