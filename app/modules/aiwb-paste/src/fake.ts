// `aiwb-paste` in JS, for the tests of the box's controller (app/src/platform/chipinput/imagepaste.ts) and nothing else. `mount(tag)` /
// `unmount(tag)` are the platform's text view coming and going: `setImagePaste` resolves true for a mounted tag (and records it; 0 takes
// it off), false for any other, a tick later, as the real one answers from the UI thread. `paste` is what the native side does on a
// paste of images into a box that takes them. `calls()` is every `setImagePaste` in order, `taking()` the tags that take images now.
import type { AiwbPasteEvents, AiwbPasteModule } from "./AiwbPaste.ts";

export type FakeAiwbPaste = {
  module: AiwbPasteModule;
  mount(tag: number): void;
  unmount(tag: number): void;
  paste(tag: number, uris: string[]): void;
  calls(): [number, number][];
  taking(): number[];
  listening(): number;
  settle(): Promise<void>;
};

export function createFakeAiwbPaste(): FakeAiwbPaste {
  const listeners = new Set<AiwbPasteEvents["onImages"]>();
  const mounted = new Set<number>();
  const taking = new Map<number, number>();
  const log: [number, number][] = [];
  let pending: Promise<unknown> = Promise.resolve();
  return {
    module: {
      setImagePaste: (tag, maxBytes) => {
        log.push([tag, maxBytes]);
        const answer = new Promise<boolean>((resolve) => setTimeout(() => {
          if (!mounted.has(tag)) return resolve(false);
          if (maxBytes > 0) taking.set(tag, maxBytes);
          else taking.delete(tag);
          resolve(true);
        }, 0));
        pending = Promise.all([pending, answer]);
        return answer;
      },
      addListener: (_name, listener) => {
        listeners.add(listener);
        return { remove: () => { listeners.delete(listener); } };
      },
    },
    mount: (tag) => { mounted.add(tag); },
    unmount: (tag) => { mounted.delete(tag); taking.delete(tag); },
    paste: (tag, uris) => { if (taking.has(tag)) for (const l of [...listeners]) l({ tag, uris }); },
    calls: () => [...log],
    taking: () => [...taking.keys()],
    listening: () => listeners.size,
    settle: async () => {
      for (;;) {
        const n = log.length;
        await pending;
        await new Promise((r) => setTimeout(r, 0));
        if (log.length === n) return;
      }
    },
  };
}
