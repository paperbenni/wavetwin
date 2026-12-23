export type FlashToastType = 'success' | 'info' | 'warning' | 'error';

export type FlashToast = {
    type: FlashToastType;
    message: string;
};

export type LibrarySummary = {
    id: string;
    name: string;
    root: string;
    trackCount: number;
    groupCount: number;
    reclaimableBytes: number;
    lastScanAt: string | null;
};

export type LibraryRef = {
    id: string;
    name?: string;
    root?: string;
    lastScanAt?: string | null;
    error?: string | { message?: string } | null;
};

export type ScanPhase = 'idle' | 'discovering' | 'fingerprinting' | 'analyzing' | 'done' | 'failed';

export type ScanState = {
    phase?: string;
    completed?: number;
    total?: number;
    currentFile?: string;
    message?: string;
    startedAt?: string;
};

export type ScoreComponent = {
    label: string;
    points: number;
};

export type Score = {
    total: number;
    components?: ScoreComponent[];
};

export type CopySummary = {
    trackId: number;
    filename: string;
    relativeDir: string;
    path?: string;
    format: string;
    codec: string;
    bitrateKbps: number;
    sampleRateHz: number;
    sizeBytes: number;
    durationSec: number;
    title?: string;
    artist?: string;
    album?: string;
    mime?: string;
    audioUrl: string;
    score?: Score;
    recommended?: boolean;
};

export type GroupCopy = CopySummary & {
    score: Score;
    recommended?: boolean;
};

export type Pairwise = {
    trackA?: number;
    trackB?: number;
    a?: number;
    b?: number;
    ratio?: number;
    durationDiffSec?: number;
    direct?: boolean;
    excluded?: boolean;
};

export type NormalizedPair = {
    trackA: number;
    trackB: number;
    ratio: number;
    durationDiffSec: number;
    direct: boolean;
    excluded: boolean;
};

export type GroupDetail = {
    id: string;
    title: string;
    subtitle?: string;
    artist?: string;
    album?: string;
    reclaimableBytes?: number;
    copies?: GroupCopy[];
    pairwise?: Pairwise[];
};

export type RemovedNotice = {
    type: 'removed';
    batchId?: string;
    fileCount?: number;
    totalBytes?: number;
};

export type RestoreStatus = 'restored' | 'conflict' | 'error';

export type RestoredNotice = {
    type: 'restored';
    status: RestoreStatus;
    batchId?: string;
    fileCount?: number;
    totalBytes?: number;
    message?: string;
    conflicts?: string[];
    existingPaths?: string[];
};

export type FalsePositiveNotice = {
    type: 'false_positive';
};

export type LibraryNotice = RemovedNotice | RestoredNotice | FalsePositiveNotice;

export type RestoreResult = {
    batchId?: string;
    status: RestoreStatus;
    fileCount?: number;
    totalBytes?: number;
    message?: string;
    conflicts?: string[];
    existingPaths?: string[];
    code?: string;
};

export type FlashPayload = {
    toast?: FlashToast;
    libraryNotice?: LibraryNotice;
    restoreResult?: RestoreResult;
    [key: string]: unknown;
};

export type SharedProps = {
    auth?: { enabled?: boolean };
    libraries?: LibrarySummary[];
    flash?: FlashPayload;
    errors?: Record<string, string | string[] | undefined>;
    [key: string]: unknown;
};

export type BrowseDirectory = {
    name: string;
    path: string;
};

export type BrowseState = {
    path: string;
    displayPath?: string;
    parent?: string | null;
    home?: string;
    directories?: BrowseDirectory[];
    error?: string | null;
};

export type HomeProps = SharedProps & {
    libraries?: LibrarySummary[];
    libraryError?: string | { message?: string } | null;
};

export type AddLibraryProps = SharedProps & {
    browse: BrowseState;
};

export type Overview = {
    audioFiles?: number;
    groupCount?: number;
    reclaimableBytes?: number;
};

export type LibraryGroupRow = {
    id: string;
    title: string;
    subtitle?: string;
    copyCount?: number;
    keeperFilename?: string;
    keeperFormat?: string;
    keeperBitrateKbps?: number;
    keeperScore?: number;
    reclaimableBytes?: number;
};

export type SkippedGroup = {
    groupId?: string;
    title: string;
    reason: string;
};

export type Eligibility = {
    eligibleGroups?: number;
    removalCount?: number;
    skipped?: SkippedGroup[];
};

export type FailedFile = {
    id?: number;
    filename: string;
    path: string;
    error: string;
};

export type TabCountsInput = {
    duplicates?: number;
    groups?: number;
    groupCount?: number;
    falsePositives?: number;
    falsePositivePairs?: number;
    removed?: number;
    batches?: number;
    quarantined?: number;
    [key: string]: unknown;
};

export type LibraryErrorValue = string | { message?: string; code?: string } | null | undefined;

export type LibraryIndexProps = SharedProps & {
    library?: LibraryRef | null;
    scan?: ScanState | null;
    overview?: Overview | null;
    groups?: LibraryGroupRow[] | null;
    eligibility?: Eligibility | null;
    failedFiles?: FailedFile[] | null;
    warnings?: string[] | null;
    recoveryWarnings?: string[] | null;
    tabCounts?: TabCountsInput | null;
    counts?: TabCountsInput | null;
    falsePositiveCount?: number;
    batchCount?: number;
    removedCount?: number;
    quarantinedCount?: number;
    libraryError?: LibraryErrorValue;
    libraryNotice?: LibraryNotice | null;
    notice?: LibraryNotice | null;
};

export type GroupProps = SharedProps & {
    library?: LibraryRef | null;
    scan?: ScanState | null;
    group?: GroupDetail | null;
    pairwise?: Pairwise[] | null;
    tabCounts?: TabCountsInput | null;
    counts?: TabCountsInput | null;
    falsePositiveCount?: number;
    batchCount?: number;
    removedCount?: number;
    libraryError?: LibraryErrorValue;
};

export type PlanGroup = {
    title?: string;
    keeper: CopySummary;
    removals?: CopySummary[];
};

export type PlanSkipped = {
    title: string;
    reason: string;
};

export type Plan = {
    token: string;
    bulk?: boolean;
    phrase: string;
    removalCount?: number;
    totalBytes?: number;
    trashRoot?: string;
    trash_root?: string;
    expiresAt?: string;
    expires_at?: string;
    groups?: PlanGroup[];
    skipped?: PlanSkipped[];
};

export type Unavailable = {
    code?: string;
    message?: string;
};

export type Failure = {
    code?: string;
    message?: string;
};

export type ReviewProps = SharedProps & {
    library?: LibraryRef | null;
    scan?: ScanState | null;
    plan?: Plan | null;
    unavailable?: Unavailable | null;
    failure?: Failure | null;
};

export type RemovedBatchFile = {
    filename: string;
    relativeDir?: string;
    sizeBytes?: number;
};

export type RemovedBatch = {
    id: string;
    state?: string;
    createdAt?: string;
    restoredAt?: string | null;
    fileCount?: number;
    totalBytes?: number;
    keeperSummary?: string;
    files?: RemovedBatchFile[];
};

export type RemovedProps = SharedProps & {
    library?: LibraryRef | null;
    scan?: ScanState | null;
    trashRoot?: string;
    batches?: RemovedBatch[] | null;
    restoreResult?: RestoreResult | null;
    tabCounts?: TabCountsInput | null;
    counts?: TabCountsInput | null;
    falsePositiveCount?: number;
    batchCount?: number;
    removedCount?: number;
    libraryError?: LibraryErrorValue;
};

export type FalsePositivePair = {
    pair: string;
    trackA?: number;
    trackB?: number;
    filenameA: string;
    filenameB: string;
    relativeDirA?: string;
    relativeDirB?: string;
    ratio?: number;
    durationDiffSec?: number;
    markedAt?: string;
};

export type FalsePositivesProps = SharedProps & {
    library?: LibraryRef | null;
    scan?: ScanState | null;
    pairs?: FalsePositivePair[] | null;
    tabCounts?: TabCountsInput | null;
    counts?: TabCountsInput | null;
    falsePositiveCount?: number;
    batchCount?: number;
    removedCount?: number;
    libraryError?: LibraryErrorValue;
};

export type LoginProps = SharedProps & {
    next?: string;
    error?: string | { code?: string; message?: string } | null;
};

export type ErrorProps = SharedProps & {
    error?: { status?: number; message?: string } | string | null;
    status?: number;
    message?: string;
};

export type LibraryNotFoundProps = SharedProps & {
    library?: null;
};

export type LibraryTab = 'duplicates' | 'false-positives' | 'removed';
