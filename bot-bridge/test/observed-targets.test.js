import assert from "node:assert/strict";
import test from "node:test";

import { ObservedTargets } from "../src/observed-targets.js";

test("ObservedTargets keeps recent group and c2c targets separately with RFC3339 timestamps", () => {
  let now = Date.parse("2026-12-31T12:00:00.000Z");
  const store = new ObservedTargets({ ttlMs: 10 * 60 * 1000, maxPerType: 10, now: () => now });
  try {
    store.record("group", "group-1");
    now += 1000;
    store.record("c2c", "user-1");
    now += 1000;
    store.record("group", "group-1");
    const listed = store.list();
    assert.deepEqual(listed.groups, [
      { id: "group-1", last_seen_at: "2026-12-31T12:00:02.000Z" },
    ]);
    assert.deepEqual(listed.c2c, [
      { id: "user-1", last_seen_at: "2026-12-31T12:00:01.000Z" },
    ]);

    for (let i = 1; i <= 12; i += 1) {
      now += 10;
      store.record("group", `group-${i}`);
    }
    const groups = store.list().groups;
    assert.equal(groups.length, 10);
    assert.equal(groups.some((item) => item.id === "group-1" && item.last_seen_at !== "2026-12-31T12:00:02.000Z"), false);
    assert.equal(groups.some((item) => item.id === "group-2"), false, "oldest targets must be evicted");
    assert.equal(groups.some((item) => item.id === "group-12"), true);
    assert.equal(store.list().c2c.length, 1, "group overflow must not affect c2c");

    store.record("group", " group-trimmed ");
    assert.ok(store.list().groups.some((item) => item.id === "group-trimmed"));
    store.record("group", "bad\nid");
    store.record("group", "x".repeat(257));
    assert.equal(store.list().groups.some((item) => item.id === "bad\nid"), false);
    assert.equal(store.list().groups.some((item) => item.id.length > 256), false);

    now += 10 * 60 * 1000 + 1;
    assert.deepEqual(store.list(), { groups: [], c2c: [] });
  } finally {
    store.close();
  }
});

test("ObservedTargets ignores unknown scopes and returns empty arrays", () => {
  const store = new ObservedTargets();
  try {
    store.record("guild", "guild-1");
    store.record("c2c", "");
    assert.deepEqual(store.list(), { groups: [], c2c: [] });
  } finally {
    store.close();
  }
});
