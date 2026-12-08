#!/usr/bin/env python3
"""Generate a digest-pinned Controller deployment manifest."""
import re

ROLES = ('gateway', 'control', 'transport', 'backup', 'edge', 'relay', 'signer')
PINNED_IMAGES = {
    'postgres': 'docker.io/library/postgres@sha256:64c8b0d31e4ab6ea665e8426ea406a94bf52de3c05b3a4a8bf713704eefa9328',
    'otel': 'docker.io/otel/opentelemetry-collector@sha256:5dfb40297a8da893e4e9b6b98d3ddbdd9082f73611170d6381e355e08b235334',
}


def build_manifest(version, tag, commit, platform, migration_dir, images):
    roles = set(ROLES) | PINNED_IMAGES.keys()
    if set(images) != roles or any(not re.fullmatch(r'[^\s@]+@sha256:[0-9a-f]{64}', ref)
                                   for ref in images.values()):
        raise ValueError('expected exactly one digest-pinned reference for each production image')
    if not re.fullmatch(r'[0-9]+\.[0-9]+\.[0-9]+(?:-rc\.[1-9][0-9]*)?', version) or tag != 'v' + version:
        raise ValueError('invalid release version or tag')
    if not re.fullmatch(r'[0-9a-f]{40}', commit) or platform not in ('linux/amd64', 'linux/arm64'):
        raise ValueError('invalid source commit or platform')
    revisions = []
    for entry in (migration_dir / 'sql').glob('*.sql'):
        match = re.fullmatch(r'([0-9]+)_.+\.sql', entry.name)
        if not match or int(match[1]) < 1:
            raise ValueError(f'invalid goose migration filename: {entry.name}')
        revisions.append(int(match[1]))
    if not revisions:
        raise ValueError(f'no goose SQL migrations in {migration_dir}')
    return {'manifest_version': 2, 'release_version': version, 'release_tag': tag,
            'source_commit': commit, 'platform': platform,
            'database_migration': {'epoch': 1, 'revision': max(revisions)},
            'signer_state_version': 1, 'images': images}


if __name__ == '__main__':
    # Fixed data protocol for release-common.sh; never emit executable shell.
    print(' '.join(ROLES))
    print(PINNED_IMAGES['postgres'])
    print(PINNED_IMAGES['otel'])
