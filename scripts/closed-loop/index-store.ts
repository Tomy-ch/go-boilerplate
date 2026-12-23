/**
 * branch と窓を Feedback Issue へ結び付けるマシンローカルな索引。
 *
 * @remarks
 * 索引であって正本ではありません（`docs/design/closed-loop.md`「Where each thing lives」）。
 * 答えるのは 2 つだけ。同じ checkout 内で「この作業は既にどの Feedback Issue に属するか」と、
 * 送出を再試行できる窓はどれか。
 *
 * 窓を開く／閉じる処理はネットワークの成否に関わらず成功しなければならないので、送出でき
 * なかった通常の窓は `feedbackIssue` を持たないまま残します。
 */

/**
 * 索引の 1 件。
 *
 * @remarks
 * `feedbackIssue` がない旧コメント再送の窓は、Issue の作成状態が不明です。
 */
export type IndexEntry = {
  readonly windowId: string;
  readonly branch?: string;
  readonly parentIssue?: number;
  readonly feedbackIssue?: number;
  /** 旧形式で候補コメントの再送が保留されていたことを示す。 */
  readonly commentPending?: boolean;
  readonly candidateComment?: "retired";
  readonly updatedAt: number;
};

/** 索引全体。窓 ID を鍵にする。 */
export type IndexStore = {
  readonly entries: readonly IndexEntry[];
};

const EMPTY: IndexStore = { entries: [] };

export function isIssueNumber(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value > 0;
}

const indexFields: Record<string, (value: unknown) => boolean> = {
  windowId: (value) => typeof value === "string" && value.trim() !== "",
  branch: (value) => typeof value === "string",
  parentIssue: isIssueNumber,
  feedbackIssue: isIssueNumber,
  commentPending: (value) => typeof value === "boolean",
  candidateComment: (value) => value === "retired",
  updatedAt: (value) => typeof value === "number" && Number.isSafeInteger(value) && value >= 0,
};

export function parseWritableIndex(raw: unknown): IndexStore {
  if (typeof raw !== "object" || raw === null || Object.keys(raw).length !== 1
    || !("entries" in raw) || !Array.isArray(raw.entries)) {
    throw new Error("送出索引の形式が不正です");
  }
  const ids = new Set<string>();
  const issues = new Set<number>();
  for (const item of raw.entries as unknown[]) {
    if (typeof item !== "object" || item === null || !("windowId" in item) || typeof item.windowId !== "string"
      || !Object.entries(item).every(([key, value]) => Object.hasOwn(indexFields, key) && indexFields[key](value))) {
      throw new Error("送出索引に不正な項目があります");
    }
    if (ids.has(item.windowId)) throw new Error("送出索引に同じ窓が複数あります");
    ids.add(item.windowId);
    if ("feedbackIssue" in item && isIssueNumber(item.feedbackIssue)) {
      if (issues.has(item.feedbackIssue)) throw new Error("送出索引に同じ Issue 番号が複数あります");
      issues.add(item.feedbackIssue);
    }
  }
  return parseIndex(raw);
}

/**
 * 索引を解析する。
 *
 * @remarks
 * 壊れていれば空として扱います。索引はキャッシュであり、読めないことは
 * 「まだ何も知らない」と同じだからです。ここで例外を投げると、窓を開く処理が
 * キャッシュの破損で止まってしまいます。
 */
export function parseIndex(raw: unknown): IndexStore {
  if (typeof raw !== "object" || raw === null || !Array.isArray((raw as { entries?: unknown }).entries)) {
    return EMPTY;
  }
  const entries: IndexEntry[] = [];
  for (const item of (raw as { entries: unknown[] }).entries) {
    const entry = toEntry(item);
    if (entry !== undefined) entries.push(entry);
  }
  return { entries };
}

/**
 * 索引 1 件ぶんの生の値を型のある形にする。窓 ID を持たないものは捨てる。
 *
 * @remarks
 * 窓 ID だけが必須です。それ以外は欠けていても索引として機能し、欠けた項目は後から
 * 埋まります。逆に窓 ID の無いエントリはどの窓の話かが分からず、置いておく意味がありません。
 */
function toEntry(item: unknown): IndexEntry | undefined {
  if (typeof item !== "object" || item === null) return undefined;
  const o = item as Record<string, unknown>;
  if (typeof o.windowId !== "string" || o.windowId === "") return undefined;
  return {
    windowId: o.windowId,
    branch: typeof o.branch === "string" ? o.branch : undefined,
    parentIssue: typeof o.parentIssue === "number" ? o.parentIssue : undefined,
    feedbackIssue: typeof o.feedbackIssue === "number" ? o.feedbackIssue : undefined,
    commentPending: o.commentPending === true ? true : undefined,
    candidateComment: o.candidateComment === "retired" ? "retired" : undefined,
    updatedAt: typeof o.updatedAt === "number" ? o.updatedAt : 0,
  };
}

/** 窓 ID で引く。 */
export function findByWindow(store: IndexStore, windowId: string): IndexEntry | undefined {
  return store.entries.find((e) => e.windowId === windowId);
}

/**
 * ブランチで引く。
 *
 * @remarks
 * 同じブランチに複数の窓がぶら下がるため、最も新しいものを返します。作業を再開したとき、
 * 直前の窓に繋ぐのが自然だからです。
 */
export function findByBranch(store: IndexStore, branch: string): IndexEntry | undefined {
  return store.entries
    .filter((e) => e.branch === branch)
    .sort((a, b) => b.updatedAt - a.updatedAt)[0];
}

/** 送出対象の索引エントリーを返す。 */
export function pendingEntries(store: IndexStore): IndexEntry[] {
  return store.entries.filter(needsSend);
}

/** Feedback Issue の作成対象かを判定する。番号不明の旧コメント再送は対象から外す。 */
export function needsSend(entry: IndexEntry | undefined): boolean {
  if (entry === undefined) return true;
  return entry.feedbackIssue === undefined && entry.candidateComment !== "retired" && entry.commentPending !== true;
}

export function retireCandidateComments(store: IndexStore): IndexStore {
  if (!store.entries.some((entry) => entry.commentPending === true)) return store;
  return {
    entries: store.entries.map((entry) => {
      if (entry.commentPending !== true) return entry;
      const { commentPending: _legacy, ...retained } = entry;
      return { ...retained, candidateComment: "retired" };
    }),
  };
}

/**
 * 索引へ 1 件を書き込む。同じ窓 ID があれば置き換える。
 *
 * @remarks
 * 置き換えであって統合ではありません。呼び出し側は常に完全な entry を渡します。
 * 部分更新にすると「どちらの値が新しいか」を索引が判断することになり、
 * キャッシュが持つべきでない権限を持ってしまいます。
 */
export function upsert(store: IndexStore, entry: IndexEntry): IndexStore {
  const others = store.entries.filter((e) => e.windowId !== entry.windowId);
  return { entries: [...others, entry].sort((a, b) => a.windowId.localeCompare(b.windowId)) };
}
