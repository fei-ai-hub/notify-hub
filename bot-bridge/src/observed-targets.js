const DEFAULT_TTL_MS = 10 * 60 * 1000;
const DEFAULT_MAX_PER_TYPE = 10;
const MAX_TARGET_ID_LENGTH = 256;
const CONTROL_PATTERN = /[\p{Cc}]/u;

function codePointLength(value) {
  return Array.from(value).length;
}

export class ObservedTargets {
  constructor({
    ttlMs = DEFAULT_TTL_MS,
    maxPerType = DEFAULT_MAX_PER_TYPE,
    now = Date.now,
  } = {}) {
    if (!Number.isFinite(ttlMs) || ttlMs <= 0) {
      throw new Error("ttlMs must be positive");
    }
    if (!Number.isInteger(maxPerType) || maxPerType < 1) {
      throw new Error("maxPerType must be a positive integer");
    }
    this.ttlMs = ttlMs;
    this.maxPerType = maxPerType;
    this.now = now;
    this.targets = {
      group: new Map(),
      c2c: new Map(),
    };
    this.cleanupTimer = setInterval(
      () => this.prune(),
      Math.max(1000, Math.min(60_000, Math.floor(ttlMs / 2))),
    );
    this.cleanupTimer.unref?.();
  }

  record(scope, rawTargetID) {
    if (scope !== "group" && scope !== "c2c") return;
    if (typeof rawTargetID !== "string") return;
    const targetID = rawTargetID.trim();
    if (
      targetID === "" ||
      codePointLength(targetID) > MAX_TARGET_ID_LENGTH ||
      CONTROL_PATTERN.test(targetID)
    ) {
      return;
    }
    const current = this.now();
    this.prune(current);
    const bucket = this.targets[scope];
    if (bucket.has(targetID)) {
      bucket.delete(targetID);
    }
    bucket.set(targetID, current);
    while (bucket.size > this.maxPerType) {
      const oldest = bucket.keys().next().value;
      bucket.delete(oldest);
    }
  }

  list() {
    this.prune();
    return {
      groups: this.listScope("group"),
      c2c: this.listScope("c2c"),
    };
  }

  listScope(scope) {
    return Array.from(this.targets[scope].entries())
      .map(([id, lastSeenAt]) => ({
        id,
        last_seen_at: new Date(lastSeenAt).toISOString(),
      }))
      .sort((left, right) => {
        const diff = Date.parse(right.last_seen_at) - Date.parse(left.last_seen_at);
        return diff !== 0 ? diff : left.id.localeCompare(right.id);
      });
  }

  prune(now = this.now()) {
    const cutoff = now - this.ttlMs;
    for (const bucket of Object.values(this.targets)) {
      for (const [id, lastSeenAt] of bucket.entries()) {
        if (lastSeenAt <= cutoff) bucket.delete(id);
      }
    }
  }

  close() {
    clearInterval(this.cleanupTimer);
    this.targets.group.clear();
    this.targets.c2c.clear();
  }
}
