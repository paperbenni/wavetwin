import assert from 'node:assert/strict';
import { test } from 'node:test';
import { ensureNotMovedNotice } from './format';
import { keeperValidity, normalizePairs } from './group';
import type { GroupCopy, GroupDetail } from './types';

const copies = [
    { trackId: 1, filename: 'keeper.wav' },
    { trackId: 2, filename: 'copy.wav' },
    { trackId: 3, filename: 'other.wav' },
] as unknown as GroupCopy[];

void test('missing pairwise data invalidates every non-keeper copy', () => {
    const missingPairs = keeperValidity(copies, [], 1);
    assert.equal(missingPairs.valid, false);
    assert.deepEqual(
        missingPairs.unmatched.map((copy) => copy.trackId),
        [2, 3],
    );
});

void test('keeper validity requires direct pairs for every copy', () => {
    const group = {
        pairwise: [{ trackA: 1, trackB: 2, ratio: 0.9, durationDiffSec: 1, direct: true }],
    } as unknown as GroupDetail;
    const pairs = normalizePairs(group);
    const partial = keeperValidity(copies, pairs, 1);
    assert.equal(partial.valid, false);
    assert.deepEqual(
        partial.unmatched.map((copy) => copy.trackId),
        [3],
    );

    const complete = keeperValidity(
        copies,
        [...pairs, { trackA: 1, trackB: 3, ratio: 0.88, durationDiffSec: 1.5, direct: true, excluded: false }],
        1,
    );
    assert.equal(complete.valid, true);
    assert.equal(complete.unmatched.length, 0);
});

void test('not-moved notice copy is not duplicated', () => {
    assert.equal(
        ensureNotMovedNotice('Cannot restore this batch. Nothing was moved.'),
        'Cannot restore this batch. Nothing was moved.',
    );
    assert.equal(ensureNotMovedNotice('Cannot restore this batch.'), 'Cannot restore this batch. No files were moved.');
});
