import { useCallback, useEffect, useRef, useState } from "react";
import { AppState } from "react-native";

import { previewAPI, type BrowserState, type PreviewFrame, type PreviewInventory, type PreviewScope } from "./api.ts";
import type { BrowserInput } from "./interaction.ts";

export const errorText = (error: unknown) => error instanceof Error ? error.message : String(error);

function useForeground() {
  const [active, setActive] = useState(() => AppState.currentState !== "background" && AppState.currentState !== "inactive");
  useEffect(() => {
    const listener = AppState.addEventListener("change", (state) => setActive(state === "active"));
    return () => listener.remove();
  }, []);
  return active;
}

export function usePreviewInventory(scope: PreviewScope) {
  const foreground = useForeground();
  const [inventory, setInventory] = useState<PreviewInventory>();
  const [error, setError] = useState("");
  const [revision, renew] = useState(0);
  const refresh = useCallback(() => renew((n) => n + 1), []);

  useEffect(() => {
    if (!foreground) return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    const load = async () => {
      let delay = 1_800;
      try {
        const data = await previewAPI.list(scope, controller.signal);
        if (controller.signal.aborted) return;
        setInventory(data);
        setError("");
        if (data?.previews?.some((preview) => preview.state === "starting")) delay = 550;
      } catch (error) {
        if (controller.signal.aborted) return;
        setError(errorText(error));
        delay = 3_000;
      }
      timer = setTimeout(load, delay);
    };
    void load();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [scope, foreground, revision]);

  return { inventory, error, refresh, foreground };
}

export function usePreviewFrame(scope: PreviewScope, previewId: string | undefined, active: boolean, browser?: BrowserState) {
  const [frame, setFrame] = useState<PreviewFrame>();
  const [error, setError] = useState("");
  const tab = browser?.tab;
  const width = browser?.viewport?.width;
  const height = browser?.viewport?.height;

  useEffect(() => {
    setFrame(undefined);
    setError("");
    if (!previewId || !active) return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    const load = async () => {
      let delay = 250;
      try {
        const next = await previewAPI.frame(scope, previewId, controller.signal);
        if (controller.signal.aborted) return;
        if (next?.data) setFrame(next);
        setError("");
      } catch (error) {
        if (controller.signal.aborted) return;
        setFrame(undefined);
        setError(errorText(error));
        delay = 1_500;
      }
      timer = setTimeout(load, delay);
    };
    void load();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [scope, previewId, active, tab, width, height]);

  return { frame, error };
}

type InputQueue = { controller: AbortController; waiting: BrowserInput[]; sending: boolean };
const MAX_WAITING_INPUTS = 48;
const bounded = (value: number, limit: number) => Math.max(-limit, Math.min(limit, value));

export function usePreviewInput(scope: PreviewScope, previewId: string | undefined, onError: (error: string) => void) {
  const queue = useRef<InputQueue | null>(null);
  const errors = useRef(onError);
  errors.current = onError;
  useEffect(() => {
    if (!previewId) return;
    const active: InputQueue = { controller: new AbortController(), waiting: [], sending: false };
    queue.current = active;
    return () => { active.controller.abort(); queue.current = null; };
  }, [scope, previewId]);

  return useCallback((input: BrowserInput) => {
    const active = queue.current;
    if (!active || !previewId) return;
    const last = active.waiting.at(-1);
    if (input.action === "pointer" && input.kind === "move" && last?.action === "pointer" && last.kind === "move" && input.tab === last.tab) {
      active.waiting[active.waiting.length - 1] = input;
    } else if (input.action === "scroll" && last?.action === "scroll" && input.tab === last.tab) {
      active.waiting[active.waiting.length - 1] = { ...input, deltaX: bounded(Number(last.deltaX ?? 0) + Number(input.deltaX ?? 0), 2560),
        deltaY: bounded(Number(last.deltaY ?? 0) + Number(input.deltaY ?? 0), 2560) };
    } else if (input.action === "insert_text" && last?.action === "insert_text" && input.tab === last.tab && String(last.text).length + String(input.text).length <= 2048) {
      last.text = String(last.text) + String(input.text);
    } else {
      if (active.waiting.length >= MAX_WAITING_INPUTS) {
        if (input.action !== "pointer" || (input.kind !== "up" && input.kind !== "cancel")) {
          errors.current("The preview is still processing input. Try again shortly.");
          return;
        }
        active.waiting.pop();
      }
      active.waiting.push(input);
    }
    if (active.sending) return;
    active.sending = true;
    const drain = async () => {
      try {
        while (!active.controller.signal.aborted && active.waiting.length) {
          await previewAPI.action(scope, { ...active.waiting.shift()!, previewId }, active.controller.signal);
        }
      } catch (error) {
        active.waiting.length = 0;
        if (!active.controller.signal.aborted) errors.current(errorText(error));
      } finally {
        active.sending = false;
      }
    };
    void drain();
  }, [scope, previewId]);
}
