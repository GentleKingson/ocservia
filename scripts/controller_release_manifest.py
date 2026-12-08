#!/usr/bin/env python3
"""Generate a digest-pinned Controller deployment manifest."""
import re


def build_manifest(version, tag, commit, platform, migration_dir, images):
    roles = {'gateway', 'control', 'transport', 'backup', 'postgres', 'otel', 'edge', 'relay', 'signer'}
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
