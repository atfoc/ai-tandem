import { test } from "node:test";
import assert from "node:assert/strict";
import { answerText, askBody, askNote, canSend, foldedLines, pendingAsks, pick, questionsOf, typeOwn, type Draft } from "../src/logic/asks.ts";
import type { Item } from "../src/types.ts";

const opts = [{ label: "Red", description: "warm" }, { label: "Blue" }];
const ask = (more: Partial<Item> = {}): Item => ({
  kind: "ask", requestId: "a1",
  input: [{ header: "Colour", question: "Which?", options: opts, multiSelect: false, isSecret: false },
    { header: "Extras", question: "Which more?", options: opts, multiSelect: true, isSecret: false }],
  ...more,
});
const [single, multi] = questionsOf(ask());
const none: Draft = { picked: [], own: "" };

test("questionsOf: reads the input, tolerates a malformed one", () => {
  assert.equal(single.header, "Colour");
  assert.equal(multi.multiSelect, true);
  assert.deepEqual(questionsOf({ kind: "ask", input: null }), []);
  assert.deepEqual(questionsOf({ kind: "ask", input: [{ question: "q" }] }), [{ id: undefined, header: "", question: "q", options: [], multiSelect: false, isSecret: false }]);
});

test("single choice: picking clears the own answer, typing clears the pick", () => {
  assert.deepEqual(pick(single, { picked: [], own: "x" }, "Red"), { picked: ["Red"], own: "" });
  assert.deepEqual(pick(single, { picked: ["Red"], own: "" }, "Blue"), { picked: ["Blue"], own: "" });
  assert.deepEqual(typeOwn(single, { picked: ["Red"], own: "" }, "green"), { picked: [], own: "green" });
  assert.deepEqual(typeOwn(single, { picked: ["Red"], own: "" }, "  "), { picked: ["Red"], own: "  " });
});

test("multiple choice: picks toggle and the own answer is added to them", () => {
  const a = pick(multi, none, "Red"), b = pick(multi, a, "Blue");
  assert.deepEqual(b.picked, ["Red", "Blue"]);
  assert.deepEqual(pick(multi, b, "Red").picked, ["Blue"]);
  assert.deepEqual(typeOwn(multi, b, "teal"), { picked: ["Red", "Blue"], own: "teal" });
});

test("canSend: every question needs an answer; whitespace is none", () => {
  const qs = questionsOf(ask());
  assert.equal(canSend(qs, [{ picked: ["Red"], own: "" }]), false);
  assert.equal(canSend(qs, [{ picked: ["Red"], own: "" }, { picked: [], own: "  " }]), false);
  assert.equal(canSend(qs, [{ picked: ["Red"], own: "" }, { picked: [], own: "teal" }]), true);
  assert.equal(canSend([], []), false);
});

test("askBody: one answer per question in order, trimmed; skip has none; a subagent's ask names it", () => {
  const drafts: Draft[] = [{ picked: ["Red"], own: "" }, { picked: ["Blue"], own: " teal " }];
  assert.deepEqual(askBody(ask(), drafts), { requestId: "a1", skip: false, answers: [{ picked: ["Red"], own: "" }, { picked: ["Blue"], own: "teal" }] });
  assert.deepEqual(askBody(ask(), drafts, true), { requestId: "a1", skip: true, answers: [] });
  assert.equal(askBody(ask({ subagent: "s1" }), drafts).subagent, "s1");
  assert.equal("subagent" in askBody(ask(), drafts), false);
});

test("pendingAsks: asks with no answer at or after the end of the copied part", () => {
  const items: Item[] = [ask(), { kind: "perm" }, ask({ decided: "answered" }), ask(), ask({ decided: "closed" })];
  assert.deepEqual(pendingAsks(items, 0).map((p) => p.index), [0, 3]);
  assert.deepEqual(pendingAsks(items, 1).map((p) => p.index), [3]);
});

test("answerText and foldedLines: picks joined, own answer in quotes, a secret one hidden", () => {
  assert.equal(answerText({ picked: ["Red", "Blue"], own: "teal" }), "Red, Blue, “teal”");
  assert.equal(answerText({ own: "pw", hidden: true }), "••••••");
  assert.equal(answerText(undefined), "");
  assert.deepEqual(foldedLines(ask({ decided: "answered", answers: [{ picked: ["Red"] }, { own: "x" }] })),
    [{ head: "Colour", answer: "Red" }, { head: "Extras", answer: "“x”" }]);
});

test("askNote: the words of a skipped, replied and closed ask", () => {
  assert.equal(askNote("skipped"), "Skipped");
  assert.match(askNote("replied"), /replied/);
  assert.equal(askNote("closed"), "Closed: it was asked in the thread this was copied from");
  assert.equal(askNote("answered"), "");
});
