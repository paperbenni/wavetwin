import assert from 'node:assert/strict';
import { test } from 'node:test';
import { ensureNotMovedNotice, restoreConflictDetails } from './format';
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

void test('closed review notices never claim files were not moved', () => {
    const alreadyClosed = 'This review was already completed or cancelled. Nothing more will move from this page.';
    assert.equal(ensureNotMovedNotice(alreadyClosed), alreadyClosed);
    assert.equal(ensureNotMovedNotice(alreadyClosed).includes('No files were moved.'), false);

    const expired = 'This review expired before it was confirmed. Nothing was moved.';
    assert.equal(ensureNotMovedNotice(expired), expired);
    assert.equal(ensureNotMovedNotice(expired).includes('No files were moved.'), false);

    const missing = 'This review could no longer be found. Nothing was moved.';
    assert.equal(ensureNotMovedNotice(missing), missing);
    assert.equal(ensureNotMovedNotice(missing).includes('No files were moved.'), false);

    assert.equal(
        ensureNotMovedNotice('The confirmation text did not match.'),
        'The confirmation text did not match. No files were moved.',
    );
});

void test('restore conflicts separate existing paths from other details', () => {
    const existing = ['/music/copy.wav'];
    const missing = 'Quarantined file is missing: /music/.wavetwin/trash/batch/gone.wav';
    const split = restoreConflictDetails(existing, [...existing, missing]);
    assert.deepEqual(split.existingPaths, existing);
    assert.deepEqual(split.messages, [missing]);

    const otherOnly = restoreConflictDetails(
        [],
        [missing, 'Quarantined file changed size: /music/.wavetwin/trash/batch/changed.wav'],
    );
    assert.deepEqual(otherOnly.existingPaths, []);
    assert.deepEqual(otherOnly.messages, [
        missing,
        'Quarantined file changed size: /music/.wavetwin/trash/batch/changed.wav',
    ]);
});
