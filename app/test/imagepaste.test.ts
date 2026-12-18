// Images pasted into the native box: the controller of imagepaste.ts over the module's fake, the reading of the pasted files
// (imagepickcore.ts readPastedWith), the contract's rule of when images are the paste, and the native sides of aiwb-paste read as text
// (they cannot be compiled here without a build of the app).
import assert from "node:assert/strict";
import fs from "node:fs";
import { test } from "node:test";
import { fileURLToPath } from "node:url";

import { IMAGE_MAX_BYTES, PASTED_NAME, pastedImages } from "@aiwb/core/logic/chatimage.ts";

import { imagesArePaste } from "../modules/aiwb-paste/src/AiwbPaste.ts";
import { createFakeAiwbPaste } from "../modules/aiwb-paste/src/fake.ts";
import { imagePasteOver } from "../src/platform/chipinput/imagepaste.ts";
import { readPastedWith, type PickFs } from "../src/platform/imagepickcore.ts";

const MAX = 1000;

function setup() {
  const fake = createFakeAiwbPaste();
  const got: string[][] = [];
  const p = imagePasteOver(fake.module, MAX)((uris) => got.push(uris));
  return { fake, got, p };
}

test("a box with onImages takes images once its view is laid out, and gets the files of a paste into it", async () => {
  const { fake, got, p } = setup();
  fake.mount(7);
  p.set(true);
  await fake.settle();
  assert.deepEqual(fake.calls(), [], "no call before the view's tag is known");
  p.layout(7);
  await fake.settle();
  assert.deepEqual(fake.calls(), [[7, MAX]]);
  fake.paste(7, ["file:///cache/aiwb-paste/a.png"]);
  assert.deepEqual(got, [["file:///cache/aiwb-paste/a.png"]]);
  p.layout(7);
  await fake.settle();
  assert.equal(fake.calls().length, 1, "the same tag again asks nothing");
});

test("a box without onImages asks nothing; losing onImages takes the images off", async () => {
  const { fake, p } = setup();
  fake.mount(3);
  p.layout(3);
  await fake.settle();
  assert.deepEqual(fake.calls(), []);
  p.set(true);
  await fake.settle();
  p.set(false);
  await fake.settle();
  assert.deepEqual(fake.calls(), [[3, MAX], [3, 0]]);
  assert.deepEqual(fake.taking(), []);
});

test("a view not found yet is asked again at the next layout, not before", async () => {
  const { fake, p } = setup();
  p.set(true);
  p.layout(5);
  await fake.settle();
  assert.deepEqual(fake.calls(), [[5, MAX]]);
  assert.deepEqual(fake.taking(), []);
  fake.mount(5);
  p.layout(5);
  await fake.settle();
  assert.deepEqual(fake.calls(), [[5, MAX], [5, MAX]]);
  assert.deepEqual(fake.taking(), [5]);
});

test("a new tag: the old view takes no images, the new one does, and a paste into the old one is not the box's", async () => {
  const { fake, got, p } = setup();
  fake.mount(1);
  fake.mount(2);
  p.set(true);
  p.layout(1);
  await fake.settle();
  p.layout(2);
  await fake.settle();
  assert.deepEqual(fake.calls(), [[1, MAX], [1, 0], [2, MAX]]);
  assert.deepEqual(fake.taking(), [2]);
  fake.paste(2, ["b"]);
  assert.deepEqual(got, [["b"]]);
});

test("dispose takes the images off and stops listening, also when it comes while the call is on its way", async () => {
  const a = setup();
  a.fake.mount(4);
  a.p.set(true);
  a.p.layout(4);
  await a.fake.settle();
  a.p.dispose();
  await a.fake.settle();
  assert.deepEqual(a.fake.taking(), []);
  assert.equal(a.fake.listening(), 0);

  const b = setup();
  b.fake.mount(4);
  b.p.set(true);
  b.p.layout(4);
  b.p.dispose(); // (the call for 4 has not answered yet)
  await b.fake.settle();
  assert.deepEqual(b.fake.calls(), [[4, MAX], [4, 0]]);
  assert.deepEqual(b.fake.taking(), []);
});

test("a build without the module: nothing is called and nothing throws", () => {
  const p = imagePasteOver(null, MAX)(() => assert.fail("no paste without the module"));
  p.set(true);
  p.layout(1);
  p.dispose();
});

// ---- the pasted files, read as the picker's

const PNG = Uint8Array.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 1, 2, 3]);
function fsOf(files: Record<string, Uint8Array>): PickFs {
  class File {
    uri: string;
    constructor(uri: string) { this.uri = uri; }
    get size() { const b = files[this.uri]; if (!b) throw new Error("no file"); return b.length; }
    async bytes() { const b = files[this.uri]; if (!b) throw new Error("no file"); return b; }
  }
  return { File: File as never };
}

test("readPastedWith: each file read and typed from its bytes, named as a pasted picture, the bad ones left out with why", async () => {
  const big = new Uint8Array(IMAGE_MAX_BYTES + 1);
  big.set(PNG);
  const r = await readPastedWith(["file:///c/a.png", "file:///c/b.txt", "file:///c/gone.png", "file:///c/big.png"], fsOf({
    "file:///c/a.png": PNG,
    "file:///c/b.txt": new TextEncoder().encode("hello"),
    "file:///c/big.png": big,
  }));
  assert.deepEqual(r.files.map((f) => [f.name, f.type, f.uri]), [[PASTED_NAME, "image/png", "file:///c/a.png"]]);
  assert.deepEqual(r.skipped, [{ name: PASTED_NAME, reason: "type" }, { name: PASTED_NAME, reason: "read" }, { name: PASTED_NAME, reason: "size" }]);
});

// ---- when images are the paste: the web box's rule

test("imagesArePaste is the web box's pastedImages rule", () => {
  const file = { name: "image.png", type: "image/png" };
  for (const images of [false, true]) for (const plain of [false, true]) for (const rich of [false, true]) {
    const web = pastedImages({ plain, rich, files: images ? [file] : [] }).length > 0;
    assert.equal(imagesArePaste({ images, plain, rich }), web, JSON.stringify({ images, plain, rich }));
  }
});

// ---- the native sides, read as text

const read = (file: string) => fs.readFileSync(fileURLToPath(new URL(file, import.meta.url)), "utf8");
const swift = read("../modules/aiwb-paste/ios/AiwbPasteModule.swift");
const kotlin = read("../modules/aiwb-paste/android/src/main/java/expo/modules/aiwbpaste/AiwbPasteModule.kt");
const config = JSON.parse(read("../modules/aiwb-paste/expo-module.config.json")) as { apple: { modules: string[] }; android: { modules: string[] } };

test("expo-module.config.json names the classes the sources define", () => {
  assert.deepEqual(config.apple.modules, ["AiwbPasteModule"]);
  assert.match(swift, /public class AiwbPasteModule: Module/);
  const [android] = config.android.modules;
  const pkg = android.slice(0, android.lastIndexOf("."));
  const cls = android.slice(android.lastIndexOf(".") + 1);
  assert.match(kotlin, new RegExp(`^package ${pkg.replace(/\./g, "\\.")}$`, "m"));
  assert.match(kotlin, new RegExp(`^class ${cls} : Module\\(\\)`, "m"));
});

test("both sides are the module of the contract: its name, setImagePaste, and onImages with tag and uris", () => {
  for (const [name, src] of [["swift", swift], ["kotlin", kotlin]] as const) {
    assert.match(src, /Name\("AiwbPaste"\)/, name);
    assert.match(src, /Events\("onImages"\)/, name);
    assert.match(src, /AsyncFunction\("setImagePaste"\)/, name);
    assert.match(src, /sendEvent\("onImages", (\["tag": tag, "uris": uris\]|mapOf\("tag" to tag, "uris" to uris\))\)/, name);
  }
});

test("both sides decide by the contract's rule: plain and rich text together keep the paste a text", () => {
  assert.match(swift, /return !\(plain && rich\)/);
  assert.match(kotlin, /images && !\(plain && rich\)/);
});

test("iOS exchanges React Native's own text view methods, once, and calls them for every other paste", () => {
  assert.match(swift, /NSClassFromString\("RCTUITextView"\)/);
  assert.match(swift, /private let exchanged: Bool = \{/);
  assert.match(swift, /return aiwbPaste_canPerformAction\(action, withSender: sender\)/);
  assert.match(swift, /aiwbPaste_paste\(sender\)/);
});

test("Android listens for images on the tag's EditText, and leaves a recycled view's content alone", () => {
  assert.match(kotlin, /setOnReceiveContentListener\(edit, arrayOf\("image\/\*"\)/);
  assert.match(kotlin, /if \(view\.id != tag\) return payload/);
});
